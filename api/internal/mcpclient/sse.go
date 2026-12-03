package mcpclient

import (
	"bufio"
	"errors"
	"io"
	"net/http"
	"reflect"
	"strings"
	"time"
)

// Event is one Server-Sent Events frame.
type Event struct {
	Event string
	Data  string
	ID    string
}

// ParseSSE reads an SSE stream and invokes fn for every dispatched event.
// It follows the WHATWG event-stream parsing rules used by browsers: lines are
// separated by LF/CRLF/CR, blank lines dispatch, "data" lines are joined with
// "\n", comments (lines starting with ":") are ignored and unknown fields are
// skipped.
func ParseSSE(r io.Reader, fn func(Event) error) error {
	br := bufio.NewReader(r)
	var (
		event   string
		data    []string
		id      string
		hasData bool
	)
	dispatch := func() error {
		if !hasData && event == "" && id == "" {
			return nil
		}
		ev := Event{Event: event, Data: strings.Join(data, "\n"), ID: id}
		event, data, hasData = "", data[:0], false
		return fn(ev)
	}

	for {
		line, err := br.ReadString('\n')
		if len(line) > 0 {
			line = strings.TrimSuffix(line, "\n")
			line = strings.TrimSuffix(line, "\r")
			if line == "" {
				if derr := dispatch(); derr != nil {
					return derr
				}
			} else if strings.HasPrefix(line, ":") {
				// comment / heartbeat
			} else {
				field, value := line, ""
				if i := strings.IndexByte(line, ':'); i >= 0 {
					field, value = line[:i], line[i+1:]
					value = strings.TrimPrefix(value, " ")
				}
				switch field {
				case "event":
					event = value
				case "data":
					data = append(data, value)
					hasData = true
				case "id":
					id = value
				}
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return dispatch()
			}
			return err
		}
	}
}

// WriteEvent writes one named SSE event, flushing the response when the
// ResponseWriter supports it. Data lines containing newlines are emitted as
// multiple data: lines, exactly like the original SSE serialiser.
func WriteEvent(w io.Writer, event, data string) error {
	var b strings.Builder
	if event != "" {
		b.WriteString("event: ")
		b.WriteString(event)
		b.WriteByte('\n')
	}
	writeDataLines(&b, data)
	b.WriteByte('\n')
	return writeAll(w, b.String())
}

// WriteData writes a data-only SSE frame (no event: or id: field).
func WriteData(w io.Writer, data string) error {
	var b strings.Builder
	writeDataLines(&b, data)
	b.WriteByte('\n')
	return writeAll(w, b.String())
}

func writeDataLines(b *strings.Builder, data string) {
	lines := strings.Split(data, "\n")
	for _, line := range lines {
		b.WriteString("data: ")
		b.WriteString(line)
		b.WriteByte('\n')
	}
}

func writeAll(w io.Writer, s string) error {
	if _, err := io.WriteString(w, s); err != nil {
		return err
	}
	Flush(w)
	return nil
}

// Flush flushes an http.ResponseWriter, unwrapping middleware wrappers that
// embed (or hold) the real writer but do not implement http.Flusher themselves.
// This is required because the shared access-log middleware wraps every
// response in a struct with only Header/Write/WriteHeader.
func Flush(w io.Writer) bool {
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
		return true
	}
	if rc, ok := w.(interface{ Unwrap() http.ResponseWriter }); ok {
		if f, ok := rc.Unwrap().(http.Flusher); ok {
			f.Flush()
			return true
		}
	}
	if f := findFlusher(reflect.ValueOf(w), 0); f != nil {
		f.Flush()
		return true
	}
	return false
}

func findFlusher(v reflect.Value, depth int) http.Flusher {
	if !v.IsValid() || depth > 8 {
		return nil
	}
	if v.Kind() == reflect.Ptr {
		if v.IsNil() {
			return nil
		}
		if v.CanInterface() {
			if f, ok := v.Interface().(http.Flusher); ok {
				return f
			}
		}
		return findFlusher(v.Elem(), depth+1)
	}
	if v.Kind() != reflect.Struct {
		return nil
	}
	t := v.Type()
	for i := 0; i < v.NumField(); i++ {
		field := t.Field(i)
		if !field.IsExported() {
			continue
		}
		fv := v.Field(i)
		if !fv.CanInterface() {
			continue
		}
		if f, ok := fv.Interface().(http.Flusher); ok {
			return f
		}
		if _, ok := fv.Interface().(http.ResponseWriter); ok {
			if f := findFlusher(fv, depth+1); f != nil {
				return f
			}
		}
	}
	return nil
}

// EventStream is a small helper for writing long-lived SSE responses. It owns
// the header/keepalive conventions used by the registry test stream and the
// profile stream endpoints.
type EventStream struct {
	W http.ResponseWriter
}

// Start writes the standard SSE response headers and flushes them.
func (s *EventStream) Start() error {
	h := s.W.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("Connection", "keep-alive")
	h.Set("Access-Control-Allow-Origin", "*")
	s.W.WriteHeader(http.StatusOK)
	Flush(s.W)
	return nil
}

// SendData writes a data-only frame.
func (s *EventStream) SendData(data string) error { return WriteData(s.W, data) }

// SendEvent writes a named frame.
func (s *EventStream) SendEvent(event, data string) error {
	return WriteEvent(s.W, event, data)
}

// PollInterval is the queue poll interval shared by both SSE endpoints.
const PollInterval = time.Second
