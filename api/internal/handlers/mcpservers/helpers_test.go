package mcpservers

import (
	"bytes"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestLogoContentTypes(t *testing.T) {
	cases := []struct {
		filename string
		create   string
		update   string
	}{
		{"logo.svg", "image/svg+xml", "image/svg+xml"},
		{"logo.SVG", "image/svg+xml", "image/svg+xml"},
		{"logo.png", "image/png", "image/png"},
		{"logo.jpg", "image/jpeg", "image/jpeg"},
		{"logo.gif", "image/gif", "image/gif"},
		{"logo.webp", "image/webp", "image/webp"},
	}

	for _, tc := range cases {
		t.Run(tc.filename, func(t *testing.T) {
			if got := logoContentTypeCreate(tc.filename); got != tc.create {
				t.Errorf("logoContentTypeCreate(%q) = %q, want %q", tc.filename, got, tc.create)
			}
			if got := logoContentTypeUpdate(tc.filename); got != tc.update {
				t.Errorf("logoContentTypeUpdate(%q) = %q, want %q", tc.filename, got, tc.update)
			}
		})
	}
}

func TestParseMultipartLogoMIME(t *testing.T) {
	cases := []struct {
		name    string
		mime    string
		wantErr bool
	}{
		{"svg", "image/svg+xml", false},
		{"png", "image/png", false},
		{"webp", "image/webp", false},
		{"html", "text/html", true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			w := multipart.NewWriter(&buf)
			header := make(map[string][]string)
			header["Content-Disposition"] = []string{`form-data; name="logo"; filename="logo.svg"`}
			header["Content-Type"] = []string{tc.mime}
			part, err := w.CreatePart(header)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := part.Write([]byte(`<svg xmlns="http://www.w3.org/2000/svg"/>`)); err != nil {
				t.Fatal(err)
			}
			if err := w.Close(); err != nil {
				t.Fatal(err)
			}

			req := httptest.NewRequest(http.MethodPost, "/api/mcp/servers", &buf)
			req.Header.Set("Content-Type", w.FormDataContentType())
			form, err := parseMultipart(req, true)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected %s to be rejected", tc.mime)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseMultipart: %v", err)
			}
			if form.logoMIME != tc.mime {
				t.Fatalf("logo MIME = %q, want %q", form.logoMIME, tc.mime)
			}
			if len(form.logo) == 0 {
				t.Fatal("expected logo bytes")
			}
		})
	}
}
