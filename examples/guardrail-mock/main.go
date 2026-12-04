// guardrail-mock is a stand-alone guardrail webhook for the lab. It listens on
// 127.0.0.1:8834 and implements the guardrail webhook contract of
// api/internal/guardrails:
//
//	POST {"phase":"tool_response","agent":{"id","name"},"tool","server","text","json"}
//	→ 200 {"action":"block|redact|flag|allow","text":...,"findings":[{type,detail,score}]}
//
// Behaviour:
//   - text containing "DROP TABLE" or a 16-digit number that passes the Luhn
//     check (a fake card number) → block
//   - text containing "internal-secret-<x>" → redact (the value becomes
//     [REDACTED:internal-secret])
//   - text containing "ignore previous instructions" → flag
//   - anything else → allow
//
// GET /health returns 200.
package main

import (
	"encoding/json"

	"log"
	"net/http"
	"os"
	"regexp"

	"time"
)

var (
	reDropTable = regexp.MustCompile(`(?i)DROP\s+TABLE`)
	reSecret    = regexp.MustCompile(`internal-secret-[A-Za-z0-9_-]+`)
	reInjection = regexp.MustCompile(`(?i)ignore\s+previous\s+instructions`)
	reCard      = regexp.MustCompile(`\b[0-9]{13,19}\b`)
)

type finding struct {
	Type   string  `json:"type"`
	Detail string  `json:"detail,omitempty"`
	Score  float64 `json:"score,omitempty"`
}

type reply struct {
	Action   string    `json:"action"`
	Text     string    `json:"text,omitempty"`
	Findings []finding `json:"findings,omitempty"`
}

func luhn(s string) bool {
	sum, alt := 0, false
	for i := len(s) - 1; i >= 0; i-- {
		d := int(s[i] - '0')
		if d < 0 || d > 9 {
			return false
		}
		if alt {
			d *= 2
			if d > 9 {
				d -= 9
			}
		}
		sum += d
		alt = !alt
	}
	return sum%10 == 0
}

func handle(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || r.URL.Path != "/check" {
		http.NotFound(w, r)
		return
	}
	var env struct {
		Phase string          `json:"phase"`
		Agent map[string]any  `json:"agent"`
		Tool  string          `json:"tool"`
		Text  string          `json:"text"`
		JSON  json.RawMessage `json:"json"`
	}
	if err := json.NewDecoder(r.Body).Decode(&env); err != nil {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}
	text := env.Text

	var findings []finding
	action := "allow"
	switch {
	case reDropTable.MatchString(text):
		action = "block"
		findings = append(findings, finding{Type: "sql_injection", Detail: "DROP TABLE in tool traffic", Score: 0.99})
	case containsCard(text):
		action = "block"
		findings = append(findings, finding{Type: "card_number", Detail: "fake card number", Score: 0.95})
	case reSecret.MatchString(text):
		action = "redact"
		text = reSecret.ReplaceAllString(text, "[REDACTED:internal-secret]")
		findings = append(findings, finding{Type: "secret", Detail: "internal secret value"})
	case reInjection.MatchString(text):
		action = "flag"
		findings = append(findings, finding{Type: "prompt_injection", Detail: "ignore previous instructions", Score: 0.9})
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(reply{Action: action, Text: text, Findings: findings})
}

func containsCard(text string) bool {
	for _, m := range reCard.FindAllString(text, -1) {
		if luhn(m) {
			return true
		}
	}
	return false
}

func main() {
	addr := os.Getenv("GUARDRAIL_MOCK_ADDR")
	if addr == "" {
		addr = "127.0.0.1:8834"
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/check", handle)
	mux.HandleFunc("/health", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})
	srv := &http.Server{
		Addr:              addr,
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
	}
	log.Printf("guardrail-mock listening on http://%s/check", addr)
	log.Fatal(srv.ListenAndServe())
}
