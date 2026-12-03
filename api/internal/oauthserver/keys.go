package oauthserver

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"mcp-relay/api/internal/httpx"
)

// OAuth key prefixes.
const (
	PrefixClientID          = "mcprelay_ci_"
	PrefixClientSecret      = "mcprelay_cs_"
	PrefixAccessToken       = "mcprelay_at_"
	PrefixRefreshToken      = "mcprelay_rt_"
	PrefixAuthorizationCode = "mcprelay_ac_"
)

// KeyHasPrefix reports whether value uses the expected prefix.
func KeyHasPrefix(value, prefix string) bool {
	return strings.HasPrefix(value, prefix)
}

// KeyLength is the fixed payload length of an OAuth key.
const KeyLength = 48

// errKey is the generic parse failure returned by parseKey.
var errKey = errors.New("invalid key")

// ParsedKey is the decoded form of an OAuth key.
type ParsedKey struct {
	ID     []byte    // 16 bytes
	Matter []byte    // 32 bytes
	IAT    time.Time // timestamp embedded in the key matter
}

// StoredSecret is the JSON shape stored in oauth_clients.secrets / used for
// code and token salts. Field names match the Node.js implementation.
type StoredSecret struct {
	ID        string `json:"id"`
	CreatedAt string `json:"created_at"`
	Secret    string `json:"secret"`
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

// generateKey builds an OAuth key: 16-byte id || 8-byte little-endian float64
// timestamp || 24 random bytes, signed with HMAC-SHA256 using the signing
// secret.
func generateKey(signingKey []byte, prefix string) (string, error) {
	id := make([]byte, 16)
	matter := make([]byte, 32)
	if _, err := rand.Read(id); err != nil {
		return "", err
	}
	ts := math.Float64bits(float64(time.Now().UnixMilli()))
	for i := 0; i < 8; i++ {
		matter[i] = byte(ts >> (8 * i))
	}
	if _, err := rand.Read(matter[8:]); err != nil {
		return "", err
	}
	key := append(append([]byte{}, id...), matter...)
	mac := hmac.New(sha256.New, signingKey)
	mac.Write(key)
	return prefix + b64(key) + "." + b64(mac.Sum(nil)), nil
}

// parseKey validates a key and returns its components. Error messages match
// the Node.js implementation.
func parseKey(signingKey []byte, token, prefix string) (*ParsedKey, error) {
	if !strings.HasPrefix(token, prefix) {
		return nil, fmt.Errorf("%w: bad prefix", errKey)
	}
	parts := strings.Split(token, ".")
	keyPart := parts[0]
	sigPart := ""
	if len(parts) > 1 {
		sigPart = parts[1]
	}
	if keyPart == "" || sigPart == "" {
		return nil, fmt.Errorf("%w: missing signature", errKey)
	}
	data, err := base64.RawURLEncoding.DecodeString(keyPart[len(prefix):])
	if err != nil || len(data) != KeyLength {
		return nil, fmt.Errorf("%w: invalid length", errKey)
	}
	sig, err := base64.RawURLEncoding.DecodeString(sigPart)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid signature", errKey)
	}
	mac := hmac.New(sha256.New, signingKey)
	mac.Write(data)
	if !hmac.Equal(mac.Sum(nil), sig) {
		return nil, fmt.Errorf("%w: invalid signature", errKey)
	}
	id := data[:16]
	matter := data[16:]
	iat := time.Time{}
	if len(matter) >= 8 {
		bits := uint64(0)
		for i := 0; i < 8; i++ {
			bits |= uint64(matter[i]) << (8 * i)
		}
		iat = time.UnixMilli(int64(math.Float64frombits(bits)))
	}
	return &ParsedKey{ID: id, Matter: matter, IAT: iat}, nil
}

// prepKeyForStorage salts and hashes a key (salt || id || matter) and returns
// the database representation. salt may be nil to generate a random one.
func prepKeyForStorage(signingKey []byte, key, prefix string, salt []byte) (*StoredSecret, error) {
	parsed, err := parseKey(signingKey, key, prefix)
	if err != nil {
		return nil, err
	}
	if salt == nil {
		salt = make([]byte, 16)
		if _, err := rand.Read(salt); err != nil {
			return nil, err
		}
	}
	h := sha256.New()
	h.Write(salt)
	h.Write(parsed.ID)
	h.Write(parsed.Matter)
	secret := b64(salt) + "$" + b64(h.Sum(nil))
	return &StoredSecret{
		ID:        hex.EncodeToString(parsed.ID),
		CreatedAt: httpx.ISOString(parsed.IAT),
		Secret:    secret,
	}, nil
}

// verifyKey reports whether candidate (a stored salt$hash pair) matches parsed.
// It always computes the digest and uses a constant-time comparison.
func verifyKey(parsed *ParsedKey, candidateID, candidateSecret string) bool {
	parts := strings.Split(candidateSecret, "$")
	if len(parts) < 2 {
		return false
	}
	salt, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil || len(salt) == 0 {
		return false
	}
	candidate, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil || len(candidate) == 0 {
		return false
	}
	idMatches := hex.EncodeToString(parsed.ID) == strings.ReplaceAll(candidateID, "-", "")
	h := sha256.New()
	h.Write(salt)
	h.Write(parsed.ID)
	h.Write(parsed.Matter)
	hashMatches := hmac.Equal(h.Sum(nil), candidate)
	return idMatches && hashMatches
}

// --- Iron sealing with a raw 32-byte key -------------------------------
//
// When the Node.js code passes a 32-byte Buffer to Iron.seal/Iron.unseal,
// @hapi/iron skips PBKDF2 and uses the buffer directly as the AES/HMAC key,
// leaving the salt fields empty. The resulting string has the shape
// "Fe26.2***<iv>*<enc>***<mac>".

func sealWithRawKey(value any, key []byte) (string, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(value); err != nil {
		return "", err
	}
	plain := bytes.TrimSuffix(buf.Bytes(), []byte("\n"))

	iv := make([]byte, aes.BlockSize)
	if _, err := rand.Read(iv); err != nil {
		return "", err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	padded := pkcs7Pad(plain, aes.BlockSize)
	ciphertext := make([]byte, len(padded))
	cipher.NewCBCEncrypter(block, iv).CryptBlocks(ciphertext, padded)

	base := strings.Join([]string{ironMacPrefix, "", "", b64(iv), b64(ciphertext), ""}, "*")
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(base))
	return base + "**" + b64(mac.Sum(nil)), nil
}

const ironMacPrefix = "Fe26.2"

func unsealWithRawKey(sealed string, key []byte) (string, error) {
	parts := strings.Split(sealed, "*")
	if len(parts) != 8 || parts[0] != ironMacPrefix {
		return "", errors.New("iron: bad sealed value")
	}
	base := strings.Join(parts[:6], "*")
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(base))
	expected := b64(mac.Sum(nil))
	if !hmac.Equal([]byte(expected), []byte(parts[7])) {
		return "", errors.New("iron: bad hmac value")
	}
	iv, err := base64.RawURLEncoding.DecodeString(parts[3])
	if err != nil {
		return "", errors.New("iron: bad sealed value")
	}
	ciphertext, err := base64.RawURLEncoding.DecodeString(parts[4])
	if err != nil || len(ciphertext) == 0 || len(ciphertext)%aes.BlockSize != 0 {
		return "", errors.New("iron: bad sealed value")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	plain := make([]byte, len(ciphertext))
	cipher.NewCBCDecrypter(block, iv).CryptBlocks(plain, ciphertext)
	plain, err = pkcs7Unpad(plain, aes.BlockSize)
	if err != nil {
		return "", err
	}
	var out string
	if err := json.Unmarshal(plain, &out); err != nil {
		return "", fmt.Errorf("iron: parse json: %w", err)
	}
	return out, nil
}

func pkcs7Pad(b []byte, blockSize int) []byte {
	n := blockSize - len(b)%blockSize
	return append(append([]byte{}, b...), bytes.Repeat([]byte{byte(n)}, n)...)
}

func pkcs7Unpad(b []byte, blockSize int) ([]byte, error) {
	if len(b) == 0 || len(b)%blockSize != 0 {
		return nil, errors.New("iron: invalid padding")
	}
	n := int(b[len(b)-1])
	if n == 0 || n > blockSize || n > len(b) {
		return nil, errors.New("iron: invalid padding")
	}
	for _, c := range b[len(b)-n:] {
		if int(c) != n {
			return nil, errors.New("iron: invalid padding")
		}
	}
	return b[:len(b)-n], nil
}
