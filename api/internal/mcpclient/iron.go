package mcpclient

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
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/pbkdf2"
)

// This file implements the subset of @hapi/iron needed for SSE session ids.
// The shared internal/security package intentionally implements the default
// options only (no expiration); the original code seals SSE session ids with
// `{...Iron.defaults, ttl: 300000}`, so the expiration component of the sealed
// string matters for wire compatibility with tokens minted by the Node.js API.

const ironMacPrefix = "Fe26.2"

// SealWithTTL seals obj (which may be any JSON value, usually a string) with an
// expiration `ttl` in the future, producing a Fe26.2 string identical to
// Iron.seal(obj, password, {...Iron.defaults, ttl}).
func SealWithTTL(obj any, password string, ttl time.Duration) (string, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(obj); err != nil {
		return "", fmt.Errorf("iron: stringify: %w", err)
	}
	plain := bytes.TrimSuffix(buf.Bytes(), []byte("\n"))

	encSalt, err := ironRandomHex(32)
	if err != nil {
		return "", err
	}
	hmacSalt, err := ironRandomHex(32)
	if err != nil {
		return "", err
	}
	iv := make([]byte, 16)
	if _, err := rand.Read(iv); err != nil {
		return "", err
	}

	key := pbkdf2.Key([]byte(password), []byte(encSalt), 1, 32, sha1.New)
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	padded := ironPKCS7Pad(plain, aes.BlockSize)
	ciphertext := make([]byte, len(padded))
	cipher.NewCBCEncrypter(block, iv).CryptBlocks(ciphertext, padded)

	expiration := ""
	if ttl != 0 {
		// @hapi/iron stores the expiration as epoch milliseconds (as a string).
		expiration = strconv.FormatInt(time.Now().Add(ttl).UnixMilli(), 10)
	}

	encB64 := base64.RawURLEncoding.EncodeToString(ciphertext)
	ivB64 := base64.RawURLEncoding.EncodeToString(iv)
	macBase := strings.Join([]string{ironMacPrefix, "", encSalt, ivB64, encB64, expiration}, "*")
	mac, err := ironHMACB64(password, hmacSalt, macBase)
	if err != nil {
		return "", err
	}
	return macBase + "*" + hmacSalt + "*" + mac, nil
}

// UnsealString unwraps a Fe26.2 string produced by SealWithTTL or by
// internal/security.IronSeal and verifies the expiration component when
// present. It decodes the payload into a JSON string.
func UnsealString(sealed, password string) (string, error) {
	plain, err := unsealRaw(sealed, password)
	if err != nil {
		return "", err
	}
	var out string
	if err := json.Unmarshal(plain, &out); err != nil {
		return "", fmt.Errorf("iron: payload is not a string: %w", err)
	}
	return out, nil
}

func unsealRaw(sealed, password string) ([]byte, error) {
	parts := strings.Split(sealed, "*")
	if len(parts) != 8 {
		return nil, errors.New("iron: incorrect number of sealed components")
	}
	if parts[0] != ironMacPrefix {
		return nil, errors.New("iron: wrong mac prefix")
	}
	macBase := strings.Join(parts[:6], "*")
	expected, err := ironHMACB64(password, parts[6], macBase)
	if err != nil {
		return nil, err
	}
	if subtle.ConstantTimeCompare([]byte(expected), []byte(parts[7])) != 1 {
		return nil, errors.New("iron: bad hmac value")
	}
	if parts[5] != "" {
		exp, err := strconv.ParseInt(parts[5], 10, 64)
		if err != nil {
			return nil, errors.New("iron: bad expiration")
		}
		if time.Now().UnixMilli() > exp {
			return nil, errors.New("iron: expired seal")
		}
	}
	iv, err := base64.RawURLEncoding.DecodeString(parts[3])
	if err != nil {
		return nil, errors.New("iron: bad iv")
	}
	ciphertext, err := base64.RawURLEncoding.DecodeString(parts[4])
	if err != nil {
		return nil, errors.New("iron: bad ciphertext")
	}
	key := pbkdf2.Key([]byte(password), []byte(parts[2]), 1, 32, sha1.New)
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	if len(ciphertext) == 0 || len(ciphertext)%aes.BlockSize != 0 || len(iv) != aes.BlockSize {
		return nil, errors.New("iron: invalid sealed value")
	}
	plain := make([]byte, len(ciphertext))
	cipher.NewCBCDecrypter(block, iv).CryptBlocks(plain, ciphertext)
	return ironPKCS7Unpad(plain, aes.BlockSize)
}

func ironRandomHex(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func ironHMACB64(password, salt, data string) (string, error) {
	key := pbkdf2.Key([]byte(password), []byte(salt), 1, 32, sha1.New)
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(data))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil)), nil
}

func ironPKCS7Pad(b []byte, blockSize int) []byte {
	n := blockSize - len(b)%blockSize
	return append(append([]byte{}, b...), bytes.Repeat([]byte{byte(n)}, n)...)
}

func ironPKCS7Unpad(b []byte, blockSize int) ([]byte, error) {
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

// SealWithKey seals obj using a raw key (32 bytes) instead of a password
// string. @hapi/iron treats Buffer passwords specially: the buffer is used
// directly as the AES/HMAC key and both salt components are empty. The Node.js
// API uses this mode for per-installation DCR client secrets:
//
//	pass = sha256(IRON_SECRET || installation_id)  (raw digest, passed as Buffer)
func SealWithKey(obj any, key []byte) (string, error) {
	if len(key) < 32 {
		return "", errors.New("iron: key too small")
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(obj); err != nil {
		return "", fmt.Errorf("iron: stringify: %w", err)
	}
	plain := bytes.TrimSuffix(buf.Bytes(), []byte("\n"))
	iv := make([]byte, 16)
	if _, err := rand.Read(iv); err != nil {
		return "", err
	}
	block, err := aes.NewCipher(key[:32])
	if err != nil {
		return "", err
	}
	padded := ironPKCS7Pad(plain, aes.BlockSize)
	ciphertext := make([]byte, len(padded))
	cipher.NewCBCEncrypter(block, iv).CryptBlocks(ciphertext, padded)
	macBase := strings.Join([]string{
		ironMacPrefix, "", "", base64.RawURLEncoding.EncodeToString(iv),
		base64.RawURLEncoding.EncodeToString(ciphertext), "",
	}, "*")
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(macBase))
	return macBase + "**" + base64.RawURLEncoding.EncodeToString(mac.Sum(nil)), nil
}

// UnsealStringWithKey decrypts a SealWithKey / @hapi/iron Buffer-password seal
// whose payload is a JSON string.
func UnsealStringWithKey(sealed string, key []byte) (string, error) {
	plain, err := unsealRawWithKey(sealed, key)
	if err != nil {
		return "", err
	}
	var out string
	if err := json.Unmarshal(plain, &out); err != nil {
		return "", fmt.Errorf("iron: payload is not a string: %w", err)
	}
	return out, nil
}

func unsealRawWithKey(sealed string, key []byte) ([]byte, error) {
	if len(key) < 32 {
		return nil, errors.New("iron: key too small")
	}
	parts := strings.Split(sealed, "*")
	if len(parts) != 8 {
		return nil, errors.New("iron: incorrect number of sealed components")
	}
	if parts[0] != ironMacPrefix {
		return nil, errors.New("iron: wrong mac prefix")
	}
	macBase := strings.Join(parts[:6], "*")
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(macBase))
	expected := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	if subtle.ConstantTimeCompare([]byte(expected), []byte(parts[7])) != 1 {
		return nil, errors.New("iron: bad hmac value")
	}
	if parts[5] != "" {
		exp, err := strconv.ParseInt(parts[5], 10, 64)
		if err != nil {
			return nil, errors.New("iron: bad expiration")
		}
		if time.Now().UnixMilli() > exp {
			return nil, errors.New("iron: expired seal")
		}
	}
	iv, err := base64.RawURLEncoding.DecodeString(parts[3])
	if err != nil {
		return nil, errors.New("iron: bad iv")
	}
	ciphertext, err := base64.RawURLEncoding.DecodeString(parts[4])
	if err != nil {
		return nil, errors.New("iron: bad ciphertext")
	}
	block, err := aes.NewCipher(key[:32])
	if err != nil {
		return nil, err
	}
	if len(ciphertext) == 0 || len(ciphertext)%aes.BlockSize != 0 || len(iv) != aes.BlockSize {
		return nil, errors.New("iron: invalid sealed value")
	}
	plain := make([]byte, len(ciphertext))
	cipher.NewCBCDecrypter(block, iv).CryptBlocks(plain, ciphertext)
	return ironPKCS7Unpad(plain, aes.BlockSize)
}
