package security

import (
	"encoding/json"
	"strings"
	"testing"
)

// nodeSealed was produced by @hapi/iron with the same password and defaults;
// the Go implementation must decrypt it and produce compatible seals.
const nodeSealed = "Fe26.2**85b5b685709e3055592002d5015824eeadc7d1e269251d1c071248a3186d0d2e*GG-73dWRXfXJ0lawEQv6Zg*V8eLeHO6BleR1xYObxSAjidRlpwOgOduBOd0q-q1c2w**a879de89b7fd9ce8db2970e92fc224080adec5044c1d042a08fe3602b8342d9c*LOUan59gfV0lM16D6Q_4cq_x0embWbnLloLgfnlCM6c"

const testSecret = "0123456789abcdef0123456789abcdef"

func TestIronUnsealNodeVector(t *testing.T) {
	var out map[string]any
	if err := IronUnseal(nodeSealed, testSecret, &out); err != nil {
		t.Fatalf("unseal failed: %v", err)
	}
	if out["hello"] != "world" {
		t.Fatalf("unexpected payload: %#v", out)
	}
	if out["n"].(float64) != 42 {
		t.Fatalf("unexpected number: %#v", out["n"])
	}
}

func TestIronRoundTrip(t *testing.T) {
	in := map[string]any{"key": "sk-test", "nested": map[string]any{"a": "b"}}
	sealed, err := IronSeal(in, testSecret)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(sealed, "Fe26.2**") {
		t.Fatalf("unexpected prefix: %s", sealed)
	}
	if got := len(strings.Split(sealed, "*")); got != 8 {
		t.Fatalf("expected 8 components, got %d", got)
	}
	var out map[string]any
	if err := IronUnseal(sealed, testSecret, &out); err != nil {
		t.Fatal(err)
	}
	if out["key"] != "sk-test" {
		t.Fatalf("unexpected payload: %#v", out)
	}
}

func TestIronTamperDetection(t *testing.T) {
	sealed, err := IronSeal(map[string]any{"x": 1}, testSecret)
	if err != nil {
		t.Fatal(err)
	}
	bad := strings.Replace(sealed, "Fe26.2", "Fe26.3", 1)
	var out map[string]any
	if err := IronUnseal(bad, testSecret, &out); err == nil {
		t.Fatal("expected tampered seal to fail")
	}
	if err := IronUnseal(sealed, "another-secret-that-is-long-enough-123", &out); err == nil {
		t.Fatal("expected wrong password to fail")
	}
}

func TestSHA256Hex(t *testing.T) {
	if got := SHA256Hex("abc"); got != "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad" {
		t.Fatalf("unexpected hash: %s", got)
	}
}

func TestIronUnsealJSONAcceptsNodeStringAndLegacyObjectSeals(t *testing.T) {
	payload := map[string]any{"accessToken": "at-123", "refreshToken": "rt-456", "expiresAt": 1234}

	// Node seals JSON.stringify(token): a sealed JSON string.
	raw, _ := json.Marshal(payload)
	sealedString, err := IronSeal(string(raw), testSecret)
	if err != nil {
		t.Fatal(err)
	}
	var fromString map[string]any
	if err := IronUnsealJSON(sealedString, testSecret, &fromString); err != nil {
		t.Fatal(err)
	}
	if fromString["accessToken"] != "at-123" {
		t.Fatalf("unexpected payload: %#v", fromString)
	}

	// Earlier Go builds sealed the object directly; keep reading those rows.
	sealedObject, err := IronSeal(payload, testSecret)
	if err != nil {
		t.Fatal(err)
	}
	var fromObject map[string]any
	if err := IronUnsealJSON(sealedObject, testSecret, &fromObject); err != nil {
		t.Fatal(err)
	}
	if fromObject["accessToken"] != "at-123" {
		t.Fatalf("unexpected payload: %#v", fromObject)
	}
}
