package oauthserver

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"math"
	"strings"
	"testing"
	"time"

	"mcp-relay/api/internal/config"
)

func testSigningKey() []byte {
	return []byte("0123456789abcdef0123456789abcdef")
}

// fixtureKeyBytes rebuilds the cross-language fixture from the spec.
func fixtureKeyBytes(t *testing.T) []byte {
	t.Helper()
	id, err := hex.DecodeString("00112233445566778899aabbccddeeff")
	if err != nil {
		t.Fatal(err)
	}
	matter := make([]byte, 32)
	bits := math.Float64bits(1764799200000)
	for i := 0; i < 8; i++ {
		matter[i] = byte(bits >> (8 * i))
	}
	for i := 0; i < 24; i++ {
		matter[8+i] = byte(i)
	}
	return append(append([]byte{}, id...), matter...)
}

func TestKeyFixtureSignature(t *testing.T) {
	key := fixtureKeyBytes(t)
	mac := hmac.New(sha256.New, testSigningKey())
	mac.Write(key)
	signature := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	if signature != "euoR7D-HznH1BzysTKBmqsjRmb-MUyK3x2DG5L12Nao" {
		t.Fatalf("signature = %s", signature)
	}
	token := PrefixAccessToken + base64.RawURLEncoding.EncodeToString(key) + "." + signature
	want := "mcprelay_at_ABEiM0RVZneImaq7zN3u_wAAsKtjrnlCAAECAwQFBgcICQoLDA0ODxAREhMUFRYX.euoR7D-HznH1BzysTKBmqsjRmb-MUyK3x2DG5L12Nao"
	if token != want {
		t.Fatalf("token = %s", token)
	}
	parsed, err := parseKey(testSigningKey(), token, PrefixAccessToken)
	if err != nil {
		t.Fatal(err)
	}
	if hex.EncodeToString(parsed.ID) != "00112233445566778899aabbccddeeff" {
		t.Fatalf("id = %x", parsed.ID)
	}
	if parsed.IAT.UnixMilli() != 1764799200000 {
		t.Fatalf("iat = %d", parsed.IAT.UnixMilli())
	}
	if hex.EncodeToString(parsed.Matter) != "0000b0ab63ae7942000102030405060708090a0b0c0d0e0f1011121314151617" {
		t.Fatalf("matter = %x", parsed.Matter)
	}
}

func TestPrepKeyForStorageFixture(t *testing.T) {
	key := fixtureKeyBytes(t)
	token := PrefixAccessToken + base64.RawURLEncoding.EncodeToString(key) + "." + func() string {
		mac := hmac.New(sha256.New, testSigningKey())
		mac.Write(key)
		return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	}()
	salt := make([]byte, 16)
	for i := 0; i < 16; i++ {
		salt[i] = byte(0xa0 + i)
	}
	prepped, err := prepKeyForStorage(testSigningKey(), token, PrefixAccessToken, salt)
	if err != nil {
		t.Fatal(err)
	}
	if prepped.ID != "00112233445566778899aabbccddeeff" {
		t.Fatalf("id = %s", prepped.ID)
	}
	const wantSecret = "oKGio6SlpqeoqaqrrK2urw$wwDQoc8QC0YVi_HReNtNE0c_PQHOHw9UxSfSysyloVw"
	if prepped.Secret != wantSecret {
		t.Fatalf("secret = %s", prepped.Secret)
	}
	parsed, _ := parseKey(testSigningKey(), token, PrefixAccessToken)
	if !verifyKey(parsed, prepped.ID, prepped.Secret) {
		t.Fatal("verifyKey rejected the fixture")
	}
	if verifyKey(parsed, "ffffffffffffffffffffffffffffffff", prepped.Secret) {
		t.Fatal("verifyKey accepted a wrong id")
	}
	if verifyKey(parsed, prepped.ID, prepped.Secret+"A") {
		t.Fatal("verifyKey accepted a tampered hash")
	}
}

func TestParseKeyErrors(t *testing.T) {
	cases := []string{
		"mcprelay_at_not-a-key",
		"mcprelay_rt_AAAA.BBBB",
		"mcprelay_at_",
	}
	for _, token := range cases {
		if _, err := parseKey(testSigningKey(), token, PrefixAccessToken); err == nil {
			t.Fatalf("expected error for %q", token)
		}
	}
	// Extra dots are ignored (only the first two segments are used).
	key := fixtureKeyBytes(t)
	mac := hmac.New(sha256.New, testSigningKey())
	mac.Write(key)
	token := PrefixAccessToken + base64.RawURLEncoding.EncodeToString(key) + "." +
		base64.RawURLEncoding.EncodeToString(mac.Sum(nil)) + ".ignored"
	if _, err := parseKey(testSigningKey(), token, PrefixAccessToken); err != nil {
		t.Fatalf("extra dot should be ignored: %v", err)
	}
}

func TestGenerateKeyRoundTrip(t *testing.T) {
	for _, prefix := range []string{
		PrefixClientID, PrefixClientSecret, PrefixAccessToken, PrefixRefreshToken, PrefixAuthorizationCode,
	} {
		token, err := generateKey(testSigningKey(), prefix)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(token, prefix) {
			t.Fatalf("token %q missing prefix %q", token, prefix)
		}
		parsed, err := parseKey(testSigningKey(), token, prefix)
		if err != nil {
			t.Fatalf("parse %q: %v", token, err)
		}
		if len(parsed.ID) != 16 || len(parsed.Matter) != 32 {
			t.Fatalf("unexpected lengths")
		}
		if time.Since(parsed.IAT) > time.Minute {
			t.Fatalf("iat too far in the past: %v", parsed.IAT)
		}
	}
}

func TestPKCEVector(t *testing.T) {
	const verifier = "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk"
	const challenge = "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM"
	if got := pkceChallenge(verifier); got != challenge {
		t.Fatalf("challenge = %s", got)
	}
	generated, generatedChallenge, err := GeneratePKCE()
	if err != nil {
		t.Fatal(err)
	}
	if len(generated) != 43 {
		t.Fatalf("verifier length = %d", len(generated))
	}
	if pkceChallenge(generated) != generatedChallenge {
		t.Fatal("generated challenge mismatch")
	}
}

func TestIronRawKeyRoundTrip(t *testing.T) {
	const plain = "mcprelay_cs_TEST_SECRET"
	key := sha256.Sum256([]byte("IRON_SECRET_X" + "install-1"))
	sealed, err := sealWithRawKey(plain, key[:])
	if err != nil {
		t.Fatal(err)
	}
	roundTripRaw, err := unsealWithRawKey(sealed, key[:])
	if err != nil {
		t.Fatal(err)
	}
	if roundTripRaw != plain {
		t.Fatalf("raw round trip = %q", roundTripRaw)
	}

	svc := &Service{IronSecret: "IRON_SECRET_X"}
	reSealed, err := svc.SealDCRSecret(plain, "", "install-1")
	if err != nil {
		t.Fatal(err)
	}
	parts := strings.Split(reSealed, "*")
	if len(parts) != 8 || parts[0] != "Fe26.2" || parts[1] != "" || parts[2] != "" || parts[5] != "" || parts[6] != "" {
		t.Fatalf("unexpected sealed shape: %q", reSealed)
	}
	roundTrip, err := svc.UnsealDCRSecret(reSealed, "", "install-1")
	if err != nil {
		t.Fatal(err)
	}
	if roundTrip != plain {
		t.Fatalf("round trip = %q", roundTrip)
	}
}

func TestNormalizeRedirectURI(t *testing.T) {
	got := NormalizeRedirectURI("HTTPS://Example.COM:443/api//profiles/cb?b=2&a=1#frag")
	want := "https://example.com/api/profiles/cb?a=1&b=2"
	if got != want {
		t.Fatalf("normalize = %q want %q", got, want)
	}
	if got := NormalizeRedirectURI("not a url"); got != "not a url" {
		t.Fatalf("invalid input changed: %q", got)
	}
}

func TestCreateCanonicalURI(t *testing.T) {
	cases := map[string]string{
		"HTTPS://Example.COM/": "https://example.com",
		"https://x/mcp/":       "https://x/mcp/",
		"https://X/mcp":        "https://x/mcp",
	}
	for in, want := range cases {
		if got := CreateCanonicalURI(in); got != want {
			t.Fatalf("canonical(%q) = %q want %q", in, got, want)
		}
	}
}

func TestParseScope(t *testing.T) {
	if scope, err := parseScope("", false); err != nil || scope != nil {
		t.Fatalf("absent scope = %v %v", scope, err)
	}
	if _, err := parseScope("", true); err == nil || err.Name != "invalid_scope" {
		t.Fatalf("empty scope should be invalid: %v", err)
	}
	scope, err := parseScope(" a  b ", true)
	if err != nil {
		t.Fatal(err)
	}
	if len(scope) != 2 || scope[0] != "a" || scope[1] != "b" {
		t.Fatalf("scope = %v", scope)
	}
}

func TestServiceSigningSecretResolution(t *testing.T) {
	cfg := &config.Config{NodeEnv: "test", SessionSecret: "0123456789abcdef0123456789abcdef"}
	secret, err := resolveSigningSecret(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if secret != cfg.SessionSecret {
		t.Fatalf("secret = %q", secret)
	}
	cfg.SessionSecret = "short"
	secret, err = resolveSigningSecret(cfg)
	if err != nil || secret != "default-dev-secret-please-change-in-production" {
		t.Fatalf("dev fallback = %q %v", secret, err)
	}
	cfg.NodeEnv = "production"
	if _, err := resolveSigningSecret(cfg); err == nil {
		t.Fatal("production should reject a short secret")
	}
}
