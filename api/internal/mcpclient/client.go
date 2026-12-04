// Package mcpclient implements the outbound MCP client/proxy used by the
// registry and profile routes. Streamable HTTP is attempted first, SSE is used
// as a fallback only for 405/406/Method Not Allowed/Not Found failures,
// connections are never pooled, tool names are prefixed with the server name
// and the first failure aborts a multi-server tool listing.
package mcpclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// SupportedProtocolVersions is the set of MCP protocol versions accepted
// during the initialize handshake (SDK 1.17.4).
var SupportedProtocolVersions = []string{
	"2025-06-18",
	"2025-03-26",
	"2024-11-05",
	"2024-10-07",
}

// ClientVersion is the version advertised in clientInfo.
const ClientVersion = "1.0.0"

// ConnectTimeout is the per-server connection timeout (the SDK's 30s race).
const ConnectTimeout = 30 * time.Second

// Backend is an in-process tool source attached to a server config. The
// gateway serves OpenAPI-backed servers through it instead of an MCP endpoint;
// listing, calling and the handshake skip the network.
type Backend interface {
	ListTools(ctx context.Context) ([]map[string]any, error)
	CallTool(ctx context.Context, name string, args any) (json.RawMessage, error)
}

// ServerConfig is one upstream MCP server entry.
type ServerConfig struct {
	Name        string
	Endpoint    string
	Headers     map[string]string
	AccessToken string
	// Backend, when set, replaces the upstream MCP connection.
	Backend Backend
}

// JSONRPCError is a JSON-RPC level error returned by an upstream server.
type JSONRPCError struct {
	Code    int
	Message string
	Data    any
}

func (e *JSONRPCError) Error() string {
	return fmt.Sprintf("MCP error %d: %s", e.Code, e.Message)
}

// Client is a single-connection MCP client. Every operation creates a fresh
// client (no pooling), matching the original proxy.
type Client struct {
	cfg    ServerConfig
	http   *http.Client
	tr     transport
	nextID int64
	sid    string
}

// New creates a client for one server. It does not connect.
func New(cfg ServerConfig) *Client {
	return &Client{
		cfg:  cfg,
		http: &http.Client{},
	}
}

// transport abstracts Streamable HTTP and the SSE fallback.
type transport interface {
	start(ctx context.Context) error
	do(ctx context.Context, msg map[string]any) (json.RawMessage, error)
	notify(ctx context.Context, msg map[string]any) error
	close() error
}

// Connect performs the MCP initialize handshake, trying Streamable HTTP first
// and falling back to SSE when the connection error matches the SDK's fallback
// conditions.
func (c *Client) Connect(ctx context.Context) error {
	if c.cfg.Backend != nil {
		return nil
	}
	attemptCtx, cancel := context.WithTimeout(ctx, ConnectTimeout)
	err := c.connectOnce(attemptCtx, false)
	timedOut := ctx.Err() == nil && errors.Is(attemptCtx.Err(), context.DeadlineExceeded)
	cancel()
	if err == nil {
		return nil
	}
	c.closeTransport()
	if timedOut {
		return fmt.Errorf("Connection timeout after 30 seconds for %s", c.cfg.Name)
	}
	if ShouldFallbackToSSE(err) {
		if sseErr := c.connectOnce(ctx, true); sseErr != nil {
			c.closeTransport()
			return sseErr
		}
		return nil
	}
	return err
}

// ShouldFallbackToSSE reports whether an error matches the SDK's fallback
// regexp /(405|406|Method Not Allowed|Not Found)/i.
func ShouldFallbackToSSE(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	for _, needle := range []string{"405", "406", "method not allowed", "not found"} {
		if strings.Contains(msg, needle) {
			return true
		}
	}
	return false
}

func (c *Client) connectOnce(ctx context.Context, useSSE bool) error {
	u, err := url.Parse(c.cfg.Endpoint)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return fmt.Errorf("Failed to create client for %s: invalid endpoint %q", c.cfg.Name, c.cfg.Endpoint)
	}

	var tr transport
	if useSSE {
		tr = newSSETransport(c.cfg)
	} else {
		tr = newStreamableTransport(c.cfg)
	}
	c.tr = tr
	if err := tr.start(ctx); err != nil {
		return err
	}

	raw, err := c.call(ctx, "initialize", map[string]any{
		"protocolVersion": "2025-06-18",
		"capabilities": map[string]any{
			"tools": map[string]any{"listChanged": true},
		},
		"clientInfo": map[string]any{
			"name":    "proxy-client-" + c.cfg.Name,
			"version": ClientVersion,
		},
	})
	if err != nil {
		return err
	}
	var result struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		return fmt.Errorf("invalid initialize result: %w", err)
	}
	if !isSupportedProtocol(result.ProtocolVersion) {
		return fmt.Errorf("Server's protocol version is not supported: %s", result.ProtocolVersion)
	}
	if err := tr.notify(ctx, map[string]any{
		"jsonrpc": "2.0",
		"method":  "notifications/initialized",
	}); err != nil {
		return err
	}
	return nil
}

func isSupportedProtocol(v string) bool {
	for _, s := range SupportedProtocolVersions {
		if s == v {
			return true
		}
	}
	return false
}

// ListTools calls tools/list and returns the upstream tool objects unchanged
// (no prefixing).
func (c *Client) ListTools(ctx context.Context) ([]map[string]any, error) {
	if c.cfg.Backend != nil {
		return c.cfg.Backend.ListTools(ctx)
	}
	raw, err := c.call(ctx, "tools/list", map[string]any{})
	if err != nil {
		return nil, err
	}
	var result struct {
		Tools []map[string]any `json:"tools"`
	}
	if len(raw) > 0 && raw[0] != 'n' { // not "null"
		if err := json.Unmarshal(raw, &result); err != nil {
			return nil, fmt.Errorf("invalid tools/list result: %w", err)
		}
	}
	if result.Tools == nil {
		result.Tools = []map[string]any{}
	}
	return result.Tools, nil
}

// CallTool calls tools/call and returns the raw CallToolResult object.
func (c *Client) CallTool(ctx context.Context, name string, args any) (json.RawMessage, error) {
	if c.cfg.Backend != nil {
		return c.cfg.Backend.CallTool(ctx, name, args)
	}
	if args == nil {
		args = map[string]any{}
	}
	return c.call(ctx, "tools/call", map[string]any{
		"name":      name,
		"arguments": args,
	})
}

// Close tears down the connection. For Streamable HTTP it best-effort sends
// DELETE when the server issued a session id, like the SDK.
func (c *Client) Close(ctx context.Context) error {
	c.closeTransport()
	return nil
}

func (c *Client) closeTransport() {
	if c.tr != nil {
		_ = c.tr.close()
		c.tr = nil
	}
}

func (c *Client) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	if c.tr == nil {
		return nil, errors.New("MCP client is not connected")
	}
	id := c.nextID
	c.nextID++
	msg := map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  method,
	}
	if params != nil {
		msg["params"] = params
	}
	raw, err := c.tr.do(ctx, msg)
	if err != nil {
		return nil, err
	}
	return extractResult(raw)
}

func extractResult(raw json.RawMessage) (json.RawMessage, error) {
	if len(raw) == 0 {
		return nil, errors.New("empty JSON-RPC response")
	}
	var env struct {
		Error *struct {
			Code    int             `json:"code"`
			Message string          `json:"message"`
			Data    json.RawMessage `json:"data"`
		} `json:"error"`
		Result json.RawMessage `json:"result"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, fmt.Errorf("invalid JSON-RPC response: %w", err)
	}
	if env.Error != nil {
		var data any
		if len(env.Error.Data) > 0 {
			_ = json.Unmarshal(env.Error.Data, &data)
		}
		return nil, &JSONRPCError{Code: env.Error.Code, Message: env.Error.Message, Data: data}
	}
	return env.Result, nil
}

// ---------------------------------------------------------------------------
// Streamable HTTP transport
// ---------------------------------------------------------------------------

type streamableTransport struct {
	endpoint string
	cfg      ServerConfig
	http     *http.Client
	mu       sync.Mutex
	sid      string
}

func newStreamableTransport(cfg ServerConfig) *streamableTransport {
	return &streamableTransport{endpoint: cfg.Endpoint, cfg: cfg, http: &http.Client{}}
}

func (t *streamableTransport) start(context.Context) error { return nil }

func (t *streamableTransport) do(ctx context.Context, msg map[string]any) (json.RawMessage, error) {
	return t.post(ctx, msg, true)
}

func (t *streamableTransport) notify(ctx context.Context, msg map[string]any) error {
	_, err := t.post(ctx, msg, false)
	return err
}

func (t *streamableTransport) post(ctx context.Context, msg map[string]any, expectResponse bool) (json.RawMessage, error) {
	body, err := json.Marshal(msg)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	for k, v := range t.cfg.requestHeaders() {
		req.Header[k] = v
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	t.mu.Lock()
	if t.sid != "" {
		req.Header.Set("Mcp-Session-Id", t.sid)
	}
	t.mu.Unlock()

	resp, err := t.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if sid := resp.Header.Get("Mcp-Session-Id"); sid != "" {
		t.mu.Lock()
		t.sid = sid
		t.mu.Unlock()
	}
	if resp.StatusCode == http.StatusAccepted {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
		return nil, nil
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, httpStatusError(resp)
	}
	if !expectResponse {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
		return nil, nil
	}
	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	if strings.Contains(ct, "text/event-stream") {
		return readSSEResponse(resp.Body, msg["id"])
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	return pickResponse(raw, msg["id"])
}

func (t *streamableTransport) close() error {
	t.mu.Lock()
	sid := t.sid
	t.mu.Unlock()
	if sid == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, t.endpoint, nil)
	if err != nil {
		return nil
	}
	for k, v := range t.cfg.requestHeaders() {
		req.Header[k] = v
	}
	req.Header.Set("Mcp-Session-Id", sid)
	resp, err := t.http.Do(req)
	if err == nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
		resp.Body.Close()
	}
	return nil
}

// ---------------------------------------------------------------------------
// SSE fallback transport
// ---------------------------------------------------------------------------

type sseTransport struct {
	cfg      ServerConfig
	http     *http.Client
	mu       sync.Mutex
	postURL  string
	pending  map[string]chan json.RawMessage
	closed   bool
	readErr  error
	done     chan struct{}
	ready    chan struct{}
	readyOne sync.Once
	cancel   context.CancelFunc
	body     io.ReadCloser
}

func newSSETransport(cfg ServerConfig) *sseTransport {
	return &sseTransport{
		cfg:     cfg,
		http:    &http.Client{},
		pending: map[string]chan json.RawMessage{},
		done:    make(chan struct{}),
		ready:   make(chan struct{}),
	}
}

func (t *sseTransport) start(ctx context.Context) error {
	streamCtx, cancel := context.WithCancel(context.Background())
	t.cancel = cancel

	type result struct {
		resp *http.Response
		err  error
	}
	ch := make(chan result, 1)
	go func() {
		req, err := http.NewRequestWithContext(streamCtx, http.MethodGet, t.cfg.Endpoint, nil)
		if err != nil {
			ch <- result{err: err}
			return
		}
		for k, v := range t.cfg.requestHeaders() {
			req.Header[k] = v
		}
		req.Header.Set("Accept", "text/event-stream")
		resp, err := t.http.Do(req)
		ch <- result{resp: resp, err: err}
	}()

	select {
	case <-ctx.Done():
		cancel()
		return ctx.Err()
	case res := <-ch:
		if res.err != nil {
			cancel()
			return res.err
		}
		if res.resp.StatusCode != http.StatusOK {
			err := httpStatusError(res.resp)
			res.resp.Body.Close()
			cancel()
			return err
		}
		t.body = res.resp.Body
		go t.readLoop(streamCtx)
	}

	select {
	case <-t.ready:
		t.mu.Lock()
		postURL := t.postURL
		readErr := t.readErr
		t.mu.Unlock()
		if postURL == "" {
			if readErr != nil {
				return readErr
			}
			return errors.New("SSE stream did not provide an endpoint event")
		}
		return nil
	case <-ctx.Done():
		cancel()
		return ctx.Err()
	case <-t.done:
		t.mu.Lock()
		err := t.readErr
		t.mu.Unlock()
		if err == nil {
			err = errors.New("SSE stream closed before endpoint event")
		}
		return err
	}
}

func (t *sseTransport) readLoop(ctx context.Context) {
	err := ParseSSE(t.body, func(ev Event) error {
		switch ev.Event {
		case "endpoint":
			base, perr := url.Parse(t.cfg.Endpoint)
			if perr != nil {
				return perr
			}
			ref, perr := url.Parse(strings.TrimSpace(ev.Data))
			if perr != nil {
				return perr
			}
			resolved := base.ResolveReference(ref).String()
			t.mu.Lock()
			t.postURL = resolved
			t.mu.Unlock()
			t.readyOne.Do(func() { close(t.ready) })
		case "message", "":
			if strings.TrimSpace(ev.Data) == "" {
				return nil
			}
			t.dispatch([]byte(ev.Data))
		}
		return nil
	})
	if err != nil && !errors.Is(err, context.Canceled) {
		t.mu.Lock()
		if t.readErr == nil {
			t.readErr = err
		}
		t.mu.Unlock()
	}
	t.finish()
}

func (t *sseTransport) dispatch(raw []byte) {
	var batch []json.RawMessage
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) > 0 && trimmed[0] == '[' {
		if err := json.Unmarshal(trimmed, &batch); err != nil {
			return
		}
	} else {
		batch = []json.RawMessage{raw}
	}
	for _, item := range batch {
		var env struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if err := json.Unmarshal(item, &env); err != nil {
			continue
		}
		if len(env.ID) == 0 || env.Method != "" {
			continue
		}
		var id any
		_ = json.Unmarshal(env.ID, &id)
		key := idKey(id)
		t.mu.Lock()
		ch, ok := t.pending[key]
		t.mu.Unlock()
		if ok {
			select {
			case ch <- append(json.RawMessage(nil), item...):
			default:
			}
		}
	}
}

func (t *sseTransport) finish() {
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return
	}
	t.closed = true
	if t.readErr == nil {
		t.readErr = errors.New("SSE stream closed")
	}
	t.pending = map[string]chan json.RawMessage{}
	t.mu.Unlock()
	close(t.done)
}

func (t *sseTransport) do(ctx context.Context, msg map[string]any) (json.RawMessage, error) {
	t.mu.Lock()
	postURL := t.postURL
	closed := t.closed
	t.mu.Unlock()
	if closed {
		return nil, errors.New("SSE transport closed")
	}
	if postURL == "" {
		return nil, errors.New("SSE transport not ready")
	}
	key := idKey(msg["id"])
	ch := make(chan json.RawMessage, 1)
	t.mu.Lock()
	t.pending[key] = ch
	t.mu.Unlock()
	defer func() {
		t.mu.Lock()
		delete(t.pending, key)
		t.mu.Unlock()
	}()

	if err := t.post(ctx, postURL, msg); err != nil {
		return nil, err
	}
	select {
	case raw := <-ch:
		return raw, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-t.done:
		t.mu.Lock()
		err := t.readErr
		t.mu.Unlock()
		if err == nil {
			err = errors.New("SSE stream closed")
		}
		return nil, err
	}
}

func (t *sseTransport) notify(ctx context.Context, msg map[string]any) error {
	t.mu.Lock()
	postURL := t.postURL
	t.mu.Unlock()
	if postURL == "" {
		return errors.New("SSE transport not ready")
	}
	return t.post(ctx, postURL, msg)
}

func (t *sseTransport) post(ctx context.Context, postURL string, msg map[string]any) error {
	body, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, postURL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	for k, v := range t.cfg.requestHeaders() {
		req.Header[k] = v
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	resp, err := t.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return httpStatusError(resp)
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	return nil
}

func (t *sseTransport) close() error {
	t.mu.Lock()
	already := t.closed
	t.mu.Unlock()
	if t.cancel != nil {
		t.cancel()
	}
	if t.body != nil {
		_ = t.body.Close()
	}
	if !already {
		t.finish()
	}
	return nil
}

// ---------------------------------------------------------------------------
// Shared helpers
// ---------------------------------------------------------------------------

func (c ServerConfig) requestHeaders() http.Header {
	h := http.Header{}
	if c.AccessToken != "" {
		// OAuth mode replaces the entire configured header set.
		h.Set("Authorization", "Bearer "+c.AccessToken)
		return h
	}
	for k, v := range c.Headers {
		h.Set(k, v)
	}
	return h
}

func httpStatusError(resp *http.Response) error {
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	text := strings.TrimSpace(string(body))
	if len(text) > 300 {
		text = text[:300]
	}
	msg := fmt.Sprintf("HTTP %d %s", resp.StatusCode, http.StatusText(resp.StatusCode))
	if text != "" {
		msg += ": " + text
	}
	return errors.New(msg)
}

func readSSEResponse(r io.Reader, wantID any) (json.RawMessage, error) {
	var found json.RawMessage
	err := ParseSSE(r, func(ev Event) error {
		if ev.Event != "message" && ev.Event != "" {
			return nil
		}
		if strings.TrimSpace(ev.Data) == "" {
			return nil
		}
		raw, err := pickResponse([]byte(ev.Data), wantID)
		if err == nil {
			found = raw
			return errStopSSE
		}
		return nil
	})
	if errors.Is(err, errStopSSE) {
		return found, nil
	}
	if err != nil {
		return nil, err
	}
	if found != nil {
		return found, nil
	}
	return nil, fmt.Errorf("no JSON-RPC response for id %v", wantID)
}

var errStopSSE = errors.New("stop sse")

func pickResponse(raw []byte, wantID any) (json.RawMessage, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, errors.New("empty response")
	}
	items := []json.RawMessage{}
	if trimmed[0] == '[' {
		if err := json.Unmarshal(trimmed, &items); err != nil {
			return nil, err
		}
	} else {
		items = append(items, trimmed)
	}
	for _, item := range items {
		var env struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if err := json.Unmarshal(item, &env); err != nil {
			continue
		}
		if env.Method != "" || len(env.ID) == 0 {
			continue
		}
		var id any
		_ = json.Unmarshal(env.ID, &id)
		if idKey(id) == idKey(wantID) {
			return item, nil
		}
	}
	return nil, fmt.Errorf("no JSON-RPC response for id %v", wantID)
}

func idKey(v any) string {
	switch id := v.(type) {
	case nil:
		return "null"
	case string:
		return "s:" + id
	case json.Number:
		return "n:" + id.String()
	case float64:
		return "n:" + strconv.FormatFloat(id, 'f', -1, 64)
	case int:
		return "n:" + strconv.Itoa(id)
	case int64:
		return "n:" + strconv.FormatInt(id, 10)
	default:
		b, _ := json.Marshal(id)
		return "j:" + string(b)
	}
}
