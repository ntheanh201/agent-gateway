package oauthserver

import (
	"crypto/rand"
	"crypto/sha256"
)

// pkceChallenge returns base64url(sha256(verifier)) (S256).
func pkceChallenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return b64(sum[:])
}

// GeneratePKCE returns a 32-byte verifier and its S256 challenge, matching the
// outbound OAuthClient.generatePKCE().
func GeneratePKCE() (verifier, challenge string, err error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", "", err
	}
	verifier = b64(raw)
	return verifier, pkceChallenge(verifier), nil
}
