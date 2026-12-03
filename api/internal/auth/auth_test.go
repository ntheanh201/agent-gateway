package auth

import "testing"

func TestHasAPIKeyPrefix(t *testing.T) {
	cases := map[string]bool{
		"mcpr_current": true,
		"bearer-token": false,
		"":             false,
	}
	for value, want := range cases {
		if got := hasAPIKeyPrefix(value); got != want {
			t.Errorf("hasAPIKeyPrefix(%q) = %v, want %v", value, got, want)
		}
	}
}
