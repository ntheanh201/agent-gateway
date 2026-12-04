// Package idempotency implements the Idempotency-Key header of AAP §13: a write
// repeated with the same key returns the first result and does not run again.
package idempotency

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"time"

	"mcp-relay/api/internal/database"
	"mcp-relay/api/internal/httpx"
	"mcp-relay/api/internal/security"
)

// Header names. ReplayedHeader marks a response served from the store.
const (
	Header         = "Idempotency-Key"
	ReplayedHeader = "Idempotent-Replayed"
)

const (
	maxKeyLength = 255
	maxBodyBytes = 8 << 20
	// A claim older than this belongs to a process that died mid-request.
	staleClaim   = 5 * time.Minute
	pollInterval = 50 * time.Millisecond
	storeTimeout = 5 * time.Second
)

// inFlightWait is how long a duplicate waits for the first request to finish.
var inFlightWait = 10 * time.Second

// storedHeaders are the response headers a replay restores.
var storedHeaders = []string{"Content-Type", "Location", "Cache-Control", "Retry-After", "Mcp-Session-Id"}

// storable reports whether a response is the final result of a request. Server
// errors, and refusals made before anything ran (not authenticated, not allowed
// yet, rate limited), are not kept, so a retry with the same key can run.
func storable(status int) bool {
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusRequestTimeout, http.StatusTooManyRequests:
		return false
	}
	return status < 500
}

type fingerprint struct {
	method, path, actFor, bodySHA string
}

// Middleware applies AAP §13 to POST, PUT, PATCH and DELETE requests that carry
// an Idempotency-Key. Keys are private to scope(r) (the agent id); requests with
// an empty scope pass through untouched. Responses are buffered, so it must not
// wrap streaming routes.
func Middleware(db *database.DB, retention time.Duration, scope func(*http.Request) string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			key := r.Header.Get(Header)
			if key == "" || !writeMethod(r.Method) {
				next.ServeHTTP(w, r)
				return
			}
			owner := scope(r)
			if owner == "" {
				next.ServeHTTP(w, r)
				return
			}
			if len(key) > maxKeyLength {
				httpx.Problem(w, http.StatusBadRequest, httpx.ProblemBadRequest, "Bad Request",
					"Idempotency-Key is longer than 255 characters", "Send a shorter key, for example a UUID.", nil)
				return
			}
			var body []byte
			if r.Body != nil {
				var err error
				body, err = io.ReadAll(io.LimitReader(r.Body, maxBodyBytes+1))
				_ = r.Body.Close()
				if err != nil {
					httpx.Problem(w, http.StatusBadRequest, httpx.ProblemBadRequest, "Bad Request",
						"the request body could not be read", "Send the request again.", nil)
					return
				}
				if len(body) > maxBodyBytes {
					httpx.Problem(w, http.StatusRequestEntityTooLarge, httpx.ProblemBadRequest, "Content Too Large",
						"the request body is too large", "Send a smaller body.", nil)
					return
				}
			}
			r.Body = io.NopCloser(bytes.NewReader(body))
			fp := fingerprint{
				method:  r.Method,
				path:    r.URL.RequestURI(),
				actFor:  r.Header.Get("Act-For"),
				bodySHA: security.SHA256Hex(string(body)),
			}

			deadline := time.Now().Add(inFlightWait)
			for {
				claim, err := acquire(r.Context(), db, owner, key, fp, retention)
				if err != nil {
					unavailable(w, r, err)
					return
				}
				if claim != "" {
					run(w, r, next, db, owner, key, claim)
					return
				}
				prior, err := load(r.Context(), db, owner, key)
				if errors.Is(err, errGone) {
					continue // the first attempt was discarded; claim the key
				}
				if err != nil {
					unavailable(w, r, err)
					return
				}
				if prior.fp != fp {
					httpx.Problem(w, http.StatusUnprocessableEntity, httpx.ProblemIdempotencyKeyReuse, "Idempotency key reused",
						"this Idempotency-Key was already used with a different request",
						"Use a new Idempotency-Key for a new request; repeat a key only to retry the identical request.", nil)
					return
				}
				if prior.status != 0 {
					replay(w, prior)
					return
				}
				if time.Now().After(deadline) {
					w.Header().Set("Retry-After", "1")
					httpx.Problem(w, http.StatusConflict, httpx.ProblemIdempotencyKeyInFlight, "Request in progress",
						"the first request with this Idempotency-Key is still running",
						"Wait for Retry-After seconds and send the same request with the same key.", nil)
					return
				}
				select {
				case <-r.Context().Done():
					return
				case <-time.After(pollInterval):
				}
			}
		})
	}
}

func writeMethod(method string) bool {
	switch method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return true
	}
	return false
}

// acquire claims (scope, key). It returns "" when another attempt holds it.
func acquire(ctx context.Context, db *database.DB, scope, key string, fp fingerprint, retention time.Duration) (string, error) {
	claim := security.RandomToken(16)
	tag, err := db.Exec(ctx, `
		INSERT INTO idempotency_keys AS i (scope, key, claim, method, path, act_for, body_sha256, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, now() + make_interval(secs => $8))
		ON CONFLICT (scope, key) DO UPDATE
		   SET claim = excluded.claim, method = excluded.method, path = excluded.path,
		       act_for = excluded.act_for, body_sha256 = excluded.body_sha256,
		       status = NULL, headers = NULL, body = NULL, created_at = now(), expires_at = excluded.expires_at
		 WHERE i.expires_at <= now()
		    OR (i.status IS NULL AND i.created_at <= now() - make_interval(secs => $9)
		        AND i.method = excluded.method AND i.path = excluded.path
		        AND i.act_for = excluded.act_for AND i.body_sha256 = excluded.body_sha256)`,
		scope, key, claim, fp.method, fp.path, fp.actFor, fp.bodySHA, retention.Seconds(), staleClaim.Seconds())
	if err != nil || tag.RowsAffected() == 0 {
		return "", err
	}
	return claim, nil
}

type record struct {
	fp      fingerprint
	status  int // 0 while in flight
	headers map[string]string
	body    []byte
}

var errGone = errors.New("idempotency record is gone")

func load(ctx context.Context, db *database.DB, scope, key string) (*record, error) {
	var (
		rec     record
		status  *int
		headers []byte
	)
	err := db.QueryRow(ctx, `
		SELECT method, path, act_for, body_sha256, status, headers, body
		  FROM idempotency_keys WHERE scope = $1 AND key = $2`, scope, key).
		Scan(&rec.fp.method, &rec.fp.path, &rec.fp.actFor, &rec.fp.bodySHA, &status, &headers, &rec.body)
	if database.IsNoRows(err) {
		return nil, errGone
	}
	if err != nil {
		return nil, err
	}
	if status != nil {
		rec.status = *status
	}
	if len(headers) > 0 {
		if err := json.Unmarshal(headers, &rec.headers); err != nil {
			return nil, err
		}
	}
	return &rec, nil
}

// run executes the first request, stores its result and then sends it.
func run(w http.ResponseWriter, r *http.Request, next http.Handler, db *database.DB, scope, key, claim string) {
	// The result must be recorded even when the client has gone away.
	background := context.WithoutCancel(r.Context())
	release := func() {
		ctx, cancel := context.WithTimeout(background, storeTimeout)
		defer cancel()
		if _, err := db.Exec(ctx, `DELETE FROM idempotency_keys WHERE scope = $1 AND key = $2 AND claim = $3`,
			scope, key, claim); err != nil {
			slog.Error("release idempotency key", "error", err)
		}
	}

	rec := &recorder{header: http.Header{}}
	finished := false
	defer func() {
		if !finished { // the handler panicked
			release()
		}
	}()
	next.ServeHTTP(rec, r)
	finished = true

	status := rec.status
	if status == 0 {
		status = http.StatusOK
	}
	if storable(status) {
		headers := map[string]string{}
		for _, name := range storedHeaders {
			if v := rec.header.Get(name); v != "" {
				headers[name] = v
			}
		}
		encoded, _ := json.Marshal(headers)
		ctx, cancel := context.WithTimeout(background, storeTimeout)
		defer cancel()
		if _, err := db.Exec(ctx, `
			UPDATE idempotency_keys SET status = $4, headers = $5, body = $6
			 WHERE scope = $1 AND key = $2 AND claim = $3`,
			scope, key, claim, status, encoded, rec.body.Bytes()); err != nil {
			// Keep the claim: the request ran, so it must not run again soon.
			slog.Error("store idempotent response", "error", err)
		}
	} else {
		release()
	}

	for name, values := range rec.header {
		w.Header()[name] = values
	}
	w.WriteHeader(status)
	_, _ = w.Write(rec.body.Bytes())
}

func replay(w http.ResponseWriter, rec *record) {
	for name, v := range rec.headers {
		w.Header().Set(name, v)
	}
	w.Header().Set(ReplayedHeader, "true")
	w.WriteHeader(rec.status)
	_, _ = w.Write(rec.body)
}

func unavailable(w http.ResponseWriter, r *http.Request, err error) {
	slog.Error("idempotency store", "error", err, "method", r.Method, "url", r.URL.String())
	httpx.Problem(w, http.StatusInternalServerError, httpx.ProblemInternal, "Internal Server Error",
		"the Idempotency-Key could not be checked", "Retry with the same key.", nil)
}

// recorder buffers a response until it has been stored.
type recorder struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func (r *recorder) Header() http.Header { return r.header }

func (r *recorder) WriteHeader(status int) {
	if r.status == 0 && status >= 200 {
		r.status = status
	}
}

func (r *recorder) Write(b []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	return r.body.Write(b)
}

// Sweep removes keys past their retention.
func Sweep(ctx context.Context, db *database.DB) (int64, error) {
	tag, err := db.Exec(ctx, `DELETE FROM idempotency_keys WHERE expires_at <= now()`)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

// StartSweeper runs Sweep every interval until ctx ends.
func StartSweeper(ctx context.Context, db *database.DB, log *slog.Logger, interval time.Duration) {
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if _, err := Sweep(ctx, db); err != nil && ctx.Err() == nil && log != nil {
					log.Warn("sweep idempotency keys", "error", err)
				}
			}
		}
	}()
}
