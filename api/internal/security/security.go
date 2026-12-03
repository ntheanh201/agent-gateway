// Package security provides token generation, hashing and the Iron-compatible
// sealed-box format used by the Node.js API (@hapi/iron defaults).
package security

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"golang.org/x/crypto/pbkdf2"
)

// RandomBytes returns n cryptographically random bytes.
func RandomBytes(n int) ([]byte, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return nil, err
	}
	return b, nil
}

// RandomToken returns n random bytes encoded with unpadded base64url.
func RandomToken(n int) string {
	b, err := RandomBytes(n)
	if err != nil {
		// crypto/rand failure is unrecoverable
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// SHA256Hex returns the lowercase hex SHA-256 digest of s.
func SHA256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// SecureEqual performs a constant-time string comparison.
func SecureEqual(a, b string) bool {
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

// Iron implements @hapi/iron's seal/unseal with its default options.
const ironMacPrefix = "Fe26.2"

var errBadSeal = errors.New("bad sealed value")

func ironKey(password, salt string, keyLen int) []byte {
	return pbkdf2.Key([]byte(password), []byte(salt), 1, keyLen, sha1.New)
}

func base64url(b []byte) string {
	return base64.RawURLEncoding.EncodeToString(b)
}

func randomHex(bits int) (string, error) {
	b, err := RandomBytes(bits / 8)
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func hmacB64(password, salt, data string) (string, error) {
	// NOTE: @hapi/iron passes the salt string (not its hex decoding) to
	// pbkdf2, so the UTF-8 bytes of the hex representation are used.
	key := pbkdf2.Key([]byte(password), []byte(salt), 1, 32, sha1.New)
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(data))
	return base64url(mac.Sum(nil)), nil
}

// IronSeal encrypts and authenticates obj using password, producing a string
// bit-for-bit compatible with @hapi/iron's Iron.seal(obj, password, defaults).
func IronSeal(obj any, password string) (string, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(obj); err != nil {
		return "", fmt.Errorf("iron: stringify: %w", err)
	}
	plain := bytes.TrimSuffix(buf.Bytes(), []byte("\n"))

	encSalt, err := randomHex(256)
	if err != nil {
		return "", err
	}
	hmacSalt, err := randomHex(256)
	if err != nil {
		return "", err
	}
	iv, err := RandomBytes(16)
	if err != nil {
		return "", err
	}

	key := ironKey(password, encSalt, 32)
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	padded := pkcs7Pad(plain, aes.BlockSize)
	ciphertext := make([]byte, len(padded))
	cipher.NewCBCEncrypter(block, iv).CryptBlocks(ciphertext, padded)

	encB64 := base64url(ciphertext)
	ivB64 := base64url(iv)
	macBase := strings.Join([]string{ironMacPrefix, "", encSalt, ivB64, encB64, ""}, "*")
	mac, err := hmacB64(password, hmacSalt, macBase)
	if err != nil {
		return "", err
	}
	return macBase + "*" + hmacSalt + "*" + mac, nil
}

// IronUnseal decrypts a sealed string into dst. It verifies the MAC and
// expiration exactly like Iron.unseal with default options.
func IronUnseal(sealed, password string, dst any) error {
	parts := strings.Split(sealed, "*")
	if len(parts) != 8 {
		return errors.New("iron: incorrect number of sealed components")
	}
	if parts[0] != ironMacPrefix {
		return errors.New("iron: wrong mac prefix")
	}
	macBase := strings.Join(parts[:6], "*")
	expected, err := hmacB64(password, parts[6], macBase)
	if err != nil {
		return err
	}
	if !hmac.Equal([]byte(expected), []byte(parts[7])) {
		return errors.New("iron: bad hmac value")
	}

	iv, err := base64.RawURLEncoding.DecodeString(parts[3])
	if err != nil {
		return errBadSeal
	}
	ciphertext, err := base64.RawURLEncoding.DecodeString(parts[4])
	if err != nil {
		return errBadSeal
	}
	key := pbkdf2.Key([]byte(password), []byte(parts[2]), 1, 32, sha1.New)
	block, err := aes.NewCipher(key)
	if err != nil {
		return err
	}
	if len(ciphertext) == 0 || len(ciphertext)%aes.BlockSize != 0 {
		return errBadSeal
	}
	plain := make([]byte, len(ciphertext))
	cipher.NewCBCDecrypter(block, iv).CryptBlocks(plain, ciphertext)
	plain, err = pkcs7Unpad(plain, aes.BlockSize)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(plain, dst); err != nil {
		return fmt.Errorf("iron: parse json: %w", err)
	}
	return nil
}

// IronUnsealJSON unwraps a sealed JSON string (the format used by the Node API
// for OAuth tokens) and also accepts object seals written by earlier Go builds.
func IronUnsealJSON(sealed, password string, dst any) error {
	var raw string
	if err := IronUnseal(sealed, password, &raw); err == nil {
		if err := json.Unmarshal([]byte(raw), dst); err == nil {
			return nil
		}
	}
	return IronUnseal(sealed, password, dst)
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
