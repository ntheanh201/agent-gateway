package aigw_test

import (
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

// TestLiveLiteLLM runs the whole loop against a real LiteLLM. It only runs
// with AIGW_IT_BASE_URL and AIGW_IT_MASTER_KEY set.
func TestLiveLiteLLM(t *testing.T) {
	base, master := os.Getenv("AIGW_IT_BASE_URL"), os.Getenv("AIGW_IT_MASTER_KEY")
	if base == "" || master == "" {
		t.Skip("AIGW_IT_BASE_URL / AIGW_IT_MASTER_KEY not set")
	}
	f := setup(t, false)
	f.App.AIGW.NewProvider = nil // the real adapter
	f.App.AIGW.Wait = 8 * time.Second
	conn := f.as(adminID, "POST", "/api/aigw/connections", obj{"name": "live", "base_url": base, "master_key": master}, 200)["id"].(string)
	models := f.as(ownerID, "GET", "/api/aigw/connections/"+conn+"/status", nil, 200)["models"].([]any)
	model := models[0].(string)
	name := fmt.Sprintf("it-b2-%d", time.Now().UnixNano())
	id := f.as(ownerID, "POST", "/api/agents", obj{"name": name, "profile_id": f.profileID}, 200)["id"].(string)
	path := "/api/agents/" + id
	f.as(ownerID, "PUT", path+"/llm", obj{"enabled": true, "connection_id": conn, "models": []string{model}, "budget_usd": 5, "rpm": 50, "tpm": 100000}, 200)
	f.as(adminID, "POST", path+"/approve", nil, 200)
	secret := f.as(ownerID, "POST", path+"/llm/key", nil, 200)["key"].(string)
	// Leave no key behind in the lab when the test fails half way.
	t.Cleanup(func() { f.LoginAs(adminID); f.Do("POST", path+"/revoke", nil) })

	complete := func() int {
		t.Helper()
		req, _ := http.NewRequest("POST", base+"/v1/chat/completions",
			strings.NewReader(`{"model":"`+model+`","messages":[{"role":"user","content":"hi"}]}`))
		req.Header.Set("Authorization", "Bearer "+secret)
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	stable := func(state string) {
		t.Helper()
		before := f.audits("agent_llm_key_updated")
		f.reconcile()
		f.reconcile()
		if f.state(id) != state || f.audits("agent_llm_key_drift_repaired") != "0" || f.audits("agent_llm_key_updated") != before {
			t.Fatalf("unstable: state=%s drift=%s", f.state(id), f.audits("agent_llm_key_drift_repaired"))
		}
	}
	if code := complete(); code != 200 {
		t.Fatalf("completion: %d", code)
	}
	stable("active")
	f.as(ownerID, "PUT", path+"/llm", obj{"budget_usd": 4, "rpm": 40}, 200)
	stable("active")
	f.as(adminID, "PUT", path+"/llm", obj{"budget_usd": nil, "rpm": nil, "tpm": nil}, 200)
	stable("active")

	deadline := time.Now().Add(100 * time.Second)
	for {
		f.reconcile()
		usage := f.as(ownerID, "GET", path+"/llm", nil, 200)["usage"].(obj)
		if usage["requests_today"].(float64) >= 1 && usage["tokens_today"].(float64) > 0 {
			t.Logf("usage: %v", usage)
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("no usage pulled: %v", usage)
		}
		<-time.After(3 * time.Second)
	}
	f.as(ownerID, "POST", path+"/suspend", nil, 200)
	if code := complete(); code == 200 {
		t.Fatal("suspended agent can still call the LLM")
	}
	stable("blocked")
	f.as(ownerID, "POST", path+"/resume", nil, 200)
	if code := complete(); code != 200 {
		t.Fatalf("resumed: %d", code)
	}
	f.kill(true)
	if code := complete(); code == 200 {
		t.Fatal("kill switch does not stop LLM calls")
	}
	f.kill(false)
	old := secret
	secret = f.as(ownerID, "POST", path+"/llm/key", nil, 200)["key"].(string)
	if code := complete(); code != 200 {
		t.Fatalf("rotated key: %d", code)
	}
	secret, old = old, secret
	if code := complete(); code == 200 {
		t.Fatal("old key still works")
	}
	f.as(adminID, "POST", path+"/revoke", nil, 200)
	secret = old
	if code := complete(); code == 200 {
		t.Fatal("revoked agent can still call the LLM")
	}
	if f.state(id) != "deleted" {
		t.Fatalf("state: %s", f.state(id))
	}
}
