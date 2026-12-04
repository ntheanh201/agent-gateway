package aigw_test

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"mcp-relay/api/internal/aigw"
)

const otherKey = "sk-other-master-secret"

func (f *fixture) connect(name, baseURL string) string {
	f.t.Helper()
	return f.as(adminID, "POST", "/api/aigw/connections", obj{"name": name, "base_url": baseURL + "/", "master_key": otherKey}, 200)["id"].(string)
}

func TestConnectionCRUD(t *testing.T) {
	f := setup(t, false)
	body := obj{"name": "primary", "provider": "litellm", "base_url": otherURL, "master_key": otherKey, "default_team": "t1"}
	f.as(ownerID, "POST", "/api/aigw/connections", body, 403)
	f.LoginAs(adminID)
	req, _ := http.NewRequest("POST", f.URL("/api/aigw/connections"), strings.NewReader("{}"))
	req.Header.Set("Authorization", "Bearer "+apiKey)
	if resp, err := http.DefaultClient.Do(req); err != nil || resp.StatusCode != 403 {
		t.Fatalf("bearer: %v", err)
	}
	f.as(adminID, "POST", "/api/aigw/connections", obj{"name": "x", "base_url": "ftp://x", "master_key": "k"}, 400)

	down := f.fakes[otherURL]
	down.SetErr(fmt.Errorf("refused with " + otherKey))
	if out := f.as(adminID, "POST", "/api/aigw/connections", body, 409); strings.Contains(out["error"].(string), otherKey) {
		t.Fatalf("key in error: %v", out)
	}
	f.as(adminID, "POST", "/api/aigw/connections?force=1", body, 200)
	down.SetErr(nil)
	f.as(adminID, "POST", "/api/aigw/connections", body, 409) // name taken

	list := f.as(ownerID, "GET", "/api/aigw/connections", nil, 200)["connections"].([]any)
	c := list[0].(obj)
	id := c["id"].(string)
	if c["name"] != "primary" || c["source"] != "ui" || c["enabled"] != true || c["has_introspect_token"] != false ||
		c["agents_count"] != 0.0 || c["default_team"] != "t1" || len(c) != 12 {
		t.Fatalf("list: %v", c)
	}
	sealed := f.value(`SELECT master_key_enc FROM aigw_connections WHERE id = $1`, id)
	if strings.Contains(sealed, otherKey) {
		t.Fatal("master key stored in clear")
	}
	if s := f.as(ownerID, "GET", "/api/aigw/connections/"+id+"/status", nil, 200); s["reachable"] != true || fmt.Sprint(s["models"]) != "[other-model]" {
		t.Fatalf("status: %v", s)
	}
	f.as(ownerID, "PUT", "/api/aigw/connections/"+id, obj{"name": "y"}, 403)
	f.as(adminID, "PUT", "/api/aigw/connections/"+id, obj{"base_url": labURL}, 400) // needs the master key again
	f.as(adminID, "PUT", "/api/aigw/connections/"+id, obj{"name": "secondary", "master_key": "", "default_team": ""}, 200)
	if f.value(`SELECT master_key_enc FROM aigw_connections WHERE id = $1`, id) != sealed {
		t.Fatal("empty master_key must keep the key")
	}
	f.as(ownerID, "POST", "/api/aigw/connections/"+id+"/introspect-token", nil, 403)
	token := f.as(adminID, "POST", "/api/aigw/connections/"+id+"/introspect-token", nil, 200)["token"].(string)
	for _, path := range []string{"/api/aigw/connections", "/api/aigw/status", "/api/aigw/connections/" + id + "/status"} {
		f.LoginAs(adminID)
		_, data := f.Do("GET", path, nil)
		if strings.Contains(string(data), otherKey) || strings.Contains(string(data), token) || strings.Contains(string(data), sealed) {
			t.Fatalf("secret in %s: %s", path, data)
		}
	}
	if n := f.value(`SELECT count(*)::text FROM audit_logs WHERE position($1 in details::text) > 0 OR position($2 in details::text) > 0`, otherKey, token); n != "0" {
		t.Fatal("secret in audit log")
	}

	// In use: not deletable.
	agent := f.as(ownerID, "POST", "/api/agents", obj{"name": "user", "profile_id": f.profileID}, 200)["id"].(string)
	f.as(ownerID, "PUT", "/api/agents/"+agent+"/llm", obj{"enabled": true, "connection_id": id, "models": []string{"other-model"}}, 200)
	f.as(ownerID, "DELETE", "/api/aigw/connections/"+id, nil, 403)
	f.as(adminID, "DELETE", "/api/aigw/connections/"+id, nil, 409)
	f.as(ownerID, "POST", "/api/agents/"+agent+"/revoke", nil, 200)
	f.as(adminID, "DELETE", "/api/aigw/connections/"+id, nil, 200)
}

func TestEnvBootstrap(t *testing.T) {
	f := setup(t, true)
	cfg := *f.Config
	cfg.AIGWBaseURL, cfg.AIGWPublicBaseURL, cfg.AIGWMasterKey, cfg.AIGWIntrospectToken = labURL, publicURL, masterKey, serviceToken
	boot := func() string {
		t.Helper()
		if err := f.App.AIGW.Bootstrap(context.Background(), &cfg); err != nil {
			t.Fatal(err)
		}
		return f.value(`SELECT count(*)::text || ' ' || min(updated_at)::text || ' ' || min(master_key_enc) || ' ' || bool_and(enabled)::text FROM aigw_connections`)
	}
	first := boot()
	if boot() != first || !strings.HasPrefix(first, "1 ") {
		t.Fatal("bootstrap is not idempotent")
	}
	path := "/api/aigw/connections/" + f.connectionID
	f.as(adminID, "PUT", path, obj{"name": "renamed"}, 409)
	f.as(adminID, "PUT", path, obj{"master_key": "other"}, 409)
	f.as(adminID, "DELETE", path, nil, 409)
	f.as(adminID, "POST", path+"/introspect-token", nil, 409)
	f.as(adminID, "PUT", path, obj{"enabled": false}, 200)
	cfg.AIGWMasterKey = "sk-rotated-master"
	if after := boot(); !strings.HasSuffix(after, " false") || after == first {
		t.Fatalf("env change must apply and keep enabled: %s", after)
	}
	c := f.as(ownerID, "GET", "/api/aigw/connections", nil, 200)["connections"].([]any)[0].(obj)
	if c["source"] != "env" || c["has_introspect_token"] != true || c["public_base_url"] != publicURL {
		t.Fatalf("env connection: %v", c)
	}
}

func TestPerAgentConnection(t *testing.T) {
	f := setup(t, true)
	other := f.fakes[otherURL]
	otherID := f.connect("other", otherURL)
	id := f.agent("mover")
	path := "/api/agents/" + id + "/llm"
	_, key := f.issue(id)

	// Models are those of the chosen connection.
	f.as(adminID, "PUT", path, obj{"models": []string{"other-model"}}, 400)
	f.as(adminID, "PUT", path, obj{"connection_id": otherID}, 400)
	f.as(adminID, "PUT", path, obj{"connection_id": "33333333-3333-4333-8333-333333333333"}, 400)

	// Introspection only answers the agent's own connection.
	token := f.as(ownerID, "POST", "/api/agents/"+id+"/keys", nil, 200)["key"].(string)
	otherService := f.as(adminID, "POST", "/api/aigw/connections/"+otherID+"/introspect-token", nil, 200)["token"].(string)
	introspect := func(service string, active bool) {
		t.Helper()
		if out := f.introspect("Bearer "+service, token, 200); out["active"] != active {
			t.Fatalf("introspect: %v want %v", out, active)
		}
	}
	introspect(serviceToken, true)
	introspect(otherService, false)

	// Switching while the old AIGW is down: the old key is deleted once it is back.
	f.fake.SetErr(fmt.Errorf("down"))
	got := f.as(ownerID, "PUT", path, obj{"connection_id": otherID, "models": []string{"other-model"}}, 200)
	if got["key"] != nil || got["connection"].(obj)["name"] != "other" || got["connection"].(obj)["public_base_url"] != otherURL {
		t.Fatalf("switch: %v", got)
	}
	if f.value(`SELECT status FROM agents WHERE id = $1`, id) != "pending" {
		t.Fatal("owner switching connection needs approval")
	}
	f.as(adminID, "DELETE", "/api/aigw/connections/"+f.connectionID, nil, 409)
	f.fake.SetErr(nil)
	f.reconcile()
	if _, ok := f.fake.Key(key); ok {
		t.Fatalf("old key survived: %v", f.fake.KeyIDs())
	}
	f.as(adminID, "POST", "/api/agents/"+id+"/approve", nil, 200)
	introspect(serviceToken, false)
	introspect(otherService, true)
	out := f.as(ownerID, "POST", "/api/agents/"+id+"/llm/key", nil, 200)
	if out["public_base_url"] != otherURL || len(other.KeyIDs()) != 1 || len(f.fake.KeyIDs()) != 0 {
		t.Fatalf("issue on the new connection: %v", out["public_base_url"])
	}
	newKey := other.KeyIDs()[0]

	// A disabled connection is not called; its keys keep their state.
	f.as(adminID, "PUT", "/api/aigw/connections/"+otherID, obj{"enabled": false}, 200)
	ops := len(other.Ops())
	f.as(ownerID, "POST", "/api/agents/"+id+"/suspend", nil, 200)
	f.reconcile()
	llm := f.as(ownerID, "GET", path, nil, 200)["key"].(obj)
	if len(other.Ops()) != ops || llm["state"] != "active" || llm["last_error"] != "connection disabled" {
		t.Fatalf("disabled: %v %v", llm, other.Ops())
	}
	f.introspect("Bearer "+otherService, token, 401)
	f.as(ownerID, "POST", "/api/agents/"+id+"/llm/key", nil, 409)
	f.as(adminID, "PUT", "/api/aigw/connections/"+otherID, obj{"enabled": true}, 200)
	if k, ok := other.Key(newKey); !ok || !k.Blocked || f.state(id) != "blocked" {
		t.Fatalf("enabled again: %v %v %s", ok, k.Blocked, f.state(id))
	}
	if llm = f.as(ownerID, "GET", path, nil, 200)["key"].(obj); llm["last_error"] != nil {
		t.Fatalf("error not cleared: %v", llm)
	}
}

// The real adapter is built from the stored, decrypted master key.
func TestStoredMasterKeyReachesAdapter(t *testing.T) {
	f := setup(t, false)
	var seen string
	f.App.AIGW.NewProvider = func(_, _, key string) (aigw.Provider, error) { seen = key; return f.fake, nil }
	id := f.connect("real", labURL)
	seen = ""
	f.LoginAs(adminID)
	resp, data := f.Do("GET", "/api/aigw/connections/"+id+"/status", nil)
	if resp.StatusCode != 200 || seen != otherKey || strings.Contains(string(data), otherKey) {
		t.Fatalf("status: %d %s", resp.StatusCode, data)
	}
}
