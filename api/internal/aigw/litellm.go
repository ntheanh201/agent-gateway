package aigw

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"mcp-relay/api/internal/tracectx"
)

const (
	callTimeout = 10 * time.Second
	// maxBody bounds every admin API response.
	maxBody = 1 << 20
	// Spend log rows are large (about 11 KiB each on LiteLLM 1.108), so they
	// are read in pages with their own bound.
	logPageSize = 100
	maxLogPages = 100
	maxLogPage  = 4 << 20
	// maxLogBody bounds the unpaginated endpoint of older LiteLLM versions.
	maxLogBody = 16 << 20
	// logOverlap is re-read before "since": LiteLLM writes spend logs in
	// batches, after the call finished, so older start times can show up late.
	logOverlap = 10 * time.Minute
	// logLookback is used when Calls gets a zero "since".
	logLookback = 31 * 24 * time.Hour
	// noModels is LiteLLM's marker for "no model at all"; an empty list means all.
	noModels = "no-default-models"
)

var secretPattern = regexp.MustCompile(`sk-[A-Za-z0-9_\-]{4,}`)

type litellm struct {
	baseURL   string
	masterKey string
	client    *http.Client
}

func newLiteLLM(baseURL, masterKey string, httpClient *http.Client) (*litellm, error) {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	u, err := url.Parse(baseURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, errors.New("aigw: base URL must be an absolute http(s) URL")
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("aigw: base URL must not carry credentials, a query or a fragment")
	}
	if masterKey == "" {
		return nil, errors.New("aigw: master key is empty")
	}
	client := &http.Client{}
	if httpClient != nil {
		c := *httpClient
		client = &c
	}
	if client.Timeout <= 0 || client.Timeout > callTimeout {
		client.Timeout = callTimeout
	}
	return &litellm{baseURL: baseURL, masterKey: masterKey, client: client}, nil
}

// apiError is a non-2xx answer from LiteLLM.
type apiError struct {
	op     string
	status int
	body   string // redacted excerpt
}

func (e *apiError) Error() string {
	return fmt.Sprintf("aigw: %s: HTTP %d: %s", e.op, e.status, e.body)
}

func (l *litellm) redact(s string) string {
	s = strings.ReplaceAll(s, l.masterKey, "[redacted]")
	return secretPattern.ReplaceAllString(s, "sk-[redacted]")
}

func (l *litellm) excerpt(b []byte) string {
	s := strings.Join(strings.Fields(l.redact(string(b))), " ")
	if len(s) > 300 {
		s = strings.ToValidUTF8(s[:300], "") + "…"
	}
	return s
}

// do runs one admin API call and decodes a 2xx JSON answer into out (may be nil).
func (l *litellm) do(ctx context.Context, method, path string, query url.Values, in, out any, limit int64) error {
	op := method + " " + path
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()

	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return fmt.Errorf("aigw: %s: encode request: %w", op, err)
		}
		body = bytes.NewReader(b)
	}
	target := l.baseURL + path
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, target, body)
	if err != nil {
		return fmt.Errorf("aigw: %s: build request", op)
	}
	req.Header.Set("Authorization", "Bearer "+l.masterKey)
	req.Header.Set("Accept", "application/json")
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := l.client.Do(req)
	if err != nil {
		// *url.Error repeats the full URL, query included: keep only the cause.
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return fmt.Errorf("aigw: %s: %w", op, err)
	}
	defer resp.Body.Close()

	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return fmt.Errorf("aigw: %s: HTTP %d: read response: %w", op, resp.StatusCode, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return &apiError{op: op, status: resp.StatusCode, body: l.excerpt(data)}
	}
	if int64(len(data)) > limit {
		return fmt.Errorf("aigw: %s: HTTP %d: response larger than %d bytes", op, resp.StatusCode, limit)
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(data, out); err != nil {
		// The body of a 2xx may hold a new secret: do not quote it.
		return fmt.Errorf("aigw: %s: HTTP %d: invalid JSON response", op, resp.StatusCode)
	}
	return nil
}

// isMissingKey reports whether err says LiteLLM does not know the key. A bare
// 404 is not enough: a wrong base URL answers 404 too.
func isMissingKey(err error) bool {
	var ae *apiError
	if !errors.As(err, &ae) || ae.status == http.StatusUnauthorized || ae.status == http.StatusForbidden {
		return false
	}
	b := strings.ToLower(ae.body)
	return strings.Contains(b, "key not found") ||
		strings.Contains(b, "keys not found") ||
		strings.Contains(b, "no keys found") ||
		strings.Contains(b, "key does not exist") ||
		strings.Contains(b, "key doesn't exist")
}

func (l *litellm) keyError(err error) error {
	if isMissingKey(err) {
		return fmt.Errorf("%w (%w)", ErrNotFound, err)
	}
	return err
}

func (l *litellm) Name() string { return "litellm" }

func (l *litellm) Status(ctx context.Context) Status {
	st := Status{Provider: l.Name(), BaseURL: l.baseURL, Models: []string{}}
	if err := l.do(ctx, http.MethodGet, "/health/liveliness", nil, nil, nil, maxBody); err != nil {
		st.Error = err.Error()
		return st
	}
	st.Reachable = true
	// Readiness fails when LiteLLM lost its database.
	readyErr := l.do(ctx, http.MethodGet, "/health/readiness", nil, nil, nil, maxBody)
	// The version is optional: newer releases only give it to admins, here.
	var details struct {
		Version string `json:"litellm_version"`
	}
	if l.do(ctx, http.MethodGet, "/health/readiness/details", nil, nil, &details, maxBody) == nil {
		st.Version = details.Version
	}
	models, err := l.Models(ctx)
	if err != nil {
		st.Error = err.Error()
		return st
	}
	st.Models = models
	if readyErr != nil {
		st.Error = readyErr.Error()
	}
	return st
}

func (l *litellm) Models(ctx context.Context) ([]string, error) {
	var out struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := l.do(ctx, http.MethodGet, "/v1/models", nil, nil, &out, maxBody); err != nil {
		return nil, err
	}
	models := []string{}
	for _, m := range out.Data {
		if m.ID != "" && m.ID != noModels {
			models = append(models, m.ID)
		}
	}
	sort.Strings(models)
	return slices.Compact(models), nil
}

// keyBody is the part of /key/generate and /key/update that comes from the spec.
// Nil limits are sent as null so that an update removes them.
func keyBody(spec KeySpec) map[string]any {
	models := spec.Models
	if len(models) == 0 {
		models = []string{noModels}
	}
	metadata := spec.Metadata
	if metadata == nil {
		metadata = map[string]string{}
	}
	body := map[string]any{
		"models":     models,
		"max_budget": spec.MaxBudgetUSD,
		"rpm_limit":  spec.RPM,
		"tpm_limit":  spec.TPM,
		"metadata":   metadata,
	}
	if spec.Alias != "" {
		body["key_alias"] = spec.Alias
	}
	if spec.BudgetDuration != "" {
		body["budget_duration"] = spec.BudgetDuration
	}
	if spec.TeamID != "" {
		body["team_id"] = spec.TeamID
	}
	return body
}

func (l *litellm) CreateKey(ctx context.Context, spec KeySpec) (IssuedKey, error) {
	if len(spec.Models) == 0 {
		return IssuedKey{}, errNoModels
	}
	var out struct {
		Key     string `json:"key"`
		TokenID string `json:"token_id"`
		Token   string `json:"token"`
	}
	if err := l.do(ctx, http.MethodPost, "/key/generate", nil, keyBody(spec), &out, maxBody); err != nil {
		return IssuedKey{}, err
	}
	if out.Key == "" {
		return IssuedKey{}, errors.New("aigw: POST /key/generate: response has no key")
	}
	// The stable id is the SHA-256 of the secret; every key endpoint accepts it.
	id := out.TokenID
	if id == "" {
		id = out.Token
	}
	if id == "" || id == out.Key {
		sum := sha256.Sum256([]byte(out.Key))
		id = hex.EncodeToString(sum[:])
	}
	return IssuedKey{Secret: out.Key, ExternalID: id, Prefix: keyPrefix(out.Key)}, nil
}

// checkID rejects values that must not travel as a key id. An empty id would
// make some endpoints answer about the caller's own (master) key, and a secret
// would end up in URLs and access logs.
func checkID(externalID string) error {
	if externalID == "" {
		return ErrNotFound
	}
	if strings.HasPrefix(externalID, "sk-") {
		return errors.New("aigw: external id must be the key hash, not the secret")
	}
	return nil
}

func (l *litellm) UpdateKey(ctx context.Context, externalID string, spec KeySpec) error {
	if err := checkID(externalID); err != nil {
		return err
	}
	body := keyBody(spec)
	body["key"] = externalID
	return l.mutate(ctx, "/key/update", externalID, body)
}

func (l *litellm) SetBlocked(ctx context.Context, externalID string, blocked bool) error {
	if err := checkID(externalID); err != nil {
		return err
	}
	path := "/key/unblock"
	if blocked {
		path = "/key/block"
	}
	return l.mutate(ctx, path, externalID, map[string]any{"key": externalID})
}

func (l *litellm) DeleteKey(ctx context.Context, externalID string) error {
	if err := checkID(externalID); err != nil {
		return err
	}
	return l.mutate(ctx, "/key/delete", externalID, map[string]any{"keys": []string{externalID}})
}

// mutate posts a change to one key. Failures on a missing key are not uniform
// across endpoints, so an unrecognised one is settled by asking for the key.
func (l *litellm) mutate(ctx context.Context, path, externalID string, body any) error {
	err := l.do(ctx, http.MethodPost, path, nil, body, nil, maxBody)
	if err == nil {
		return nil
	}
	if isMissingKey(err) {
		return l.keyError(err)
	}
	var ae *apiError
	if errors.As(err, &ae) && ae.status != http.StatusUnauthorized && ae.status != http.StatusForbidden {
		if st, serr := l.KeyState(ctx, externalID); serr == nil && !st.Exists {
			return fmt.Errorf("%w (%w)", ErrNotFound, err)
		}
	}
	return err
}

func (l *litellm) KeyState(ctx context.Context, externalID string) (KeyState, error) {
	if externalID == "" {
		return KeyState{}, nil
	}
	if err := checkID(externalID); err != nil {
		return KeyState{}, err
	}
	var out struct {
		Info *struct {
			Spend         float64  `json:"spend"`
			MaxBudget     *float64 `json:"max_budget"`
			BudgetResetAt string   `json:"budget_reset_at"`
			Models        []string `json:"models"`
			RPM           *int     `json:"rpm_limit"`
			TPM           *int     `json:"tpm_limit"`
			Blocked       *bool    `json:"blocked"`
			Status        string   `json:"status"` // "active", "revoked" (blocked), "deleted"
			DeletedAt     string   `json:"deleted_at"`
		} `json:"info"`
	}
	err := l.do(ctx, http.MethodGet, "/key/info", url.Values{"key": {externalID}}, nil, &out, maxBody)
	if isMissingKey(err) {
		return KeyState{ExternalID: externalID}, nil
	}
	if err != nil {
		return KeyState{}, err
	}
	if out.Info == nil {
		return KeyState{}, errors.New("aigw: GET /key/info: response has no info")
	}
	i := out.Info
	// LiteLLM 1.108 keeps answering 200 for a deleted key, from its archive.
	if i.Status == "deleted" || i.DeletedAt != "" {
		return KeyState{ExternalID: externalID}, nil
	}
	st := KeyState{
		ExternalID:   externalID,
		Exists:       true,
		Blocked:      i.Blocked != nil && *i.Blocked,
		SpendUSD:     i.Spend,
		MaxBudgetUSD: i.MaxBudget,
		Models:       slices.DeleteFunc(append([]string{}, i.Models...), func(m string) bool { return m == noModels }),
		RPM:          i.RPM,
		TPM:          i.TPM,
	}
	if t, ok := parseTime(i.BudgetResetAt); ok {
		st.BudgetResetAt = &t
	}
	return st, nil
}

type spendLog struct {
	RequestID        string  `json:"request_id"`
	CallType         string  `json:"call_type"`
	Model            string  `json:"model"`
	ModelGroup       string  `json:"model_group"`
	Status           string  `json:"status"`
	Spend            float64 `json:"spend"`
	PromptTokens     int     `json:"prompt_tokens"`
	CompletionTokens int     `json:"completion_tokens"`
	StartTime        string  `json:"startTime"`
	EndTime          string  `json:"endTime"`
	Metadata         any     `json:"metadata"`
	SessionID        string  `json:"session_id"`
}

// trace reads the W3C trace context of a call. LiteLLM stores the trace id of a
// client's traceparent header as session_id (a UUID of its own otherwise, which
// is not a trace id). Clients may name their span, or the trace, in the
// x-litellm-spend-logs-metadata header.
func (r spendLog) trace() (traceID, parentSpanID string) {
	metadata := r.Metadata
	if s, ok := metadata.(string); ok {
		_ = json.Unmarshal([]byte(s), &metadata)
	}
	m, _ := metadata.(map[string]any)
	extra, _ := m["spend_logs_metadata"].(map[string]any)
	traceID, _ = extra["trace_id"].(string)
	if !tracectx.ValidTraceID(traceID) {
		traceID = r.SessionID
	}
	if !tracectx.ValidTraceID(traceID) {
		return "", ""
	}
	parentSpanID, _ = extra["parent_span_id"].(string)
	if !tracectx.ValidSpanID(parentSpanID) {
		parentSpanID = ""
	}
	return traceID, parentSpanID
}

func (r spendLog) status() string {
	s := r.Status
	if s == "" {
		if m, ok := r.Metadata.(map[string]any); ok {
			s, _ = m["status"].(string)
		}
	}
	if strings.EqualFold(s, "failure") {
		return "failure"
	}
	return "success"
}

func (l *litellm) Calls(ctx context.Context, externalID string, since time.Time) ([]Call, error) {
	if externalID == "" {
		return nil, ErrNotFound
	}
	if err := checkID(externalID); err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	if since.IsZero() {
		since = now.Add(-logLookback)
	} else {
		since = since.UTC().Add(-logOverlap)
	}
	// Dates are UTC; ending after tomorrow covers clock skew.
	end := now.AddDate(0, 0, 2)

	rows, err := l.pagedLogs(ctx, externalID, since, end)
	var ae *apiError
	if errors.As(err, &ae) && ae.status == http.StatusNotFound && !isMissingKey(err) {
		rows, err = l.plainLogs(ctx, externalID, since, end)
	}
	if err != nil {
		return nil, l.keyError(err)
	}
	calls := []Call{}
	for _, r := range rows {
		start, ok := parseTime(r.StartTime)
		if !ok || r.RequestID == "" || start.Before(since) {
			continue
		}
		model := r.ModelGroup // the name the agent asked for
		if model == "" {
			model = r.Model
		}
		c := Call{
			RequestID:        r.RequestID,
			Model:            model,
			Status:           r.status(),
			PromptTokens:     r.PromptTokens,
			CompletionTokens: r.CompletionTokens,
			SpendUSD:         r.Spend,
			StartedAt:        start,
		}
		c.TraceID, c.ParentSpanID = r.trace()
		if end, ok := parseTime(r.EndTime); ok && end.After(start) {
			c.DurationMS = int(end.Sub(start).Milliseconds())
		}
		calls = append(calls, c)
	}
	sort.SliceStable(calls, func(a, b int) bool { return calls[a].StartedAt.Before(calls[b].StartedAt) })
	return calls, nil
}

// pagedLogs reads /spend/logs/v2 oldest first. After maxLogPages it stops, so
// the next call, with a later "since", carries on from there.
func (l *litellm) pagedLogs(ctx context.Context, externalID string, since, end time.Time) ([]spendLog, error) {
	var rows []spendLog
	for page := 1; page <= maxLogPages; page++ {
		q := url.Values{
			"api_key":    {externalID},
			"start_date": {since.Format(time.DateTime)},
			"end_date":   {end.Format(time.DateTime)},
			"page":       {strconv.Itoa(page)},
			"page_size":  {strconv.Itoa(logPageSize)},
			"sort_by":    {"startTime"},
			"sort_order": {"asc"},
		}
		var out struct {
			Data       []spendLog `json:"data"`
			TotalPages int        `json:"total_pages"`
		}
		if err := l.do(ctx, http.MethodGet, "/spend/logs/v2", q, nil, &out, maxLogPage); err != nil {
			return nil, err
		}
		rows = append(rows, out.Data...)
		if len(out.Data) == 0 || page >= out.TotalPages {
			break
		}
	}
	return rows, nil
}

// plainLogs reads /spend/logs, for LiteLLM versions without v2. It only takes
// whole days, and without summarize=false it returns per-day totals.
func (l *litellm) plainLogs(ctx context.Context, externalID string, since, end time.Time) ([]spendLog, error) {
	q := url.Values{
		"api_key":    {externalID},
		"start_date": {since.Format(time.DateOnly)},
		"end_date":   {end.Format(time.DateOnly)},
		"summarize":  {"false"},
	}
	var rows []spendLog
	err := l.do(ctx, http.MethodGet, "/spend/logs", q, nil, &rows, maxLogBody)
	return rows, err
}

// parseTime reads LiteLLM timestamps; those without a zone are UTC.
func parseTime(s string) (time.Time, bool) {
	for _, layout := range []string{
		time.RFC3339Nano,
		"2006-01-02T15:04:05.999999999",
		"2006-01-02 15:04:05.999999999Z07:00",
		"2006-01-02 15:04:05.999999999",
	} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC(), true
		}
	}
	return time.Time{}, false
}
