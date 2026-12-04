package config

import "testing"

func TestSecureCookies(t *testing.T) {
	cases := []struct {
		origin, env string
		want        bool
	}{
		{"https://gateway.example.org", "", true},
		{"http://10.0.0.5:8820", "", false},
		{"http://localhost:5173", "", false},
		{"http://10.0.0.5:8820", "true", true},
		{"https://gateway.example.org", "false", false},
		{"https://gateway.example.org", "maybe", true},
	}
	for _, c := range cases {
		t.Setenv("SESSION_COOKIE_SECURE", c.env)
		if got := (&Config{CORSOrigin: c.origin}).SecureCookies(); got != c.want {
			t.Errorf("origin %q env %q: got %v, want %v", c.origin, c.env, got, c.want)
		}
	}
}
