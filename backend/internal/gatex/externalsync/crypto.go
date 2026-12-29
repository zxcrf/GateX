package externalsync

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"unicode/utf8"
)

const (
	// EncryptedKeyPrefix identifies AES-256-GCM encrypted API keys (spec §2.3).
	EncryptedKeyPrefix = "enc:v1:"
	// EncryptedKeyAAD is the fixed ASCII additional authenticated data bound to
	// every encrypted API key.
	EncryptedKeyAAD = "external-sync:v1"
	// EncryptedKeyMask is returned in failed items when an encrypted key cannot
	// be decrypted, so neither ciphertext nor plaintext ever leaks.
	EncryptedKeyMask = "enc:v1:****"

	aes256KeySize = 32
	gcmNonceSize  = 12
	gcmTagSize    = 16
	// maxEncryptedPayloadBytes bounds the decoded IV || ciphertext || tag bytes.
	maxEncryptedPayloadBytes = gcmNonceSize + 256 + gcmTagSize
)

// ErrKeyDecryptFailed is returned when an encrypted API key fails format
// validation, Base64 decoding, AES-GCM authentication, or UTF-8 validation.
var ErrKeyDecryptFailed = errors.New("externalsync: api key decryption failed")

var plainAPIKeyRE = regexp.MustCompile(`^[A-Za-z0-9_.-]{16,128}$`)

// ValidPlainAPIKey reports whether v satisfies GateX's API key format rule
// (16 to 128 ASCII bytes of [A-Za-z0-9_.-]).
func ValidPlainAPIKey(v string) bool {
	return plainAPIKeyRE.MatchString(v)
}

// MaskKey reveals at most the first 4 and last 4 bytes of a plaintext key.
func MaskKey(v string) string {
	if len(v) <= 8 {
		return "****"
	}
	return v[:4] + "…" + v[len(v)-4:]
}

// KeyCipher decrypts AES-256-GCM encrypted API keys using one or more
// pre-shared keys (ordered newest-first to support rotation windows).
type KeyCipher struct {
	keys [][]byte
}

// NewKeyCipher parses standard Base64-encoded 32-byte AES-256 keys.
func NewKeyCipher(b64Keys []string) (*KeyCipher, error) {
	if len(b64Keys) == 0 {
		return nil, errors.New("externalsync: at least one encryption key is required")
	}
	keys := make([][]byte, 0, len(b64Keys))
	for i, raw := range b64Keys {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			return nil, fmt.Errorf("externalsync: encryption_keys[%d] is empty", i)
		}
		k, err := base64.StdEncoding.DecodeString(trimmed)
		if err != nil {
			return nil, fmt.Errorf("externalsync: encryption_keys[%d] is not valid standard base64", i)
		}
		if len(k) != aes256KeySize {
			return nil, fmt.Errorf("externalsync: encryption_keys[%d] must decode to %d bytes, got %d", i, aes256KeySize, len(k))
		}
		keys = append(keys, k)
	}
	return &KeyCipher{keys: keys}, nil
}

// Decrypt validates the enc:v1: envelope, decodes standard Base64, splits the
// 12-byte IV and ciphertext+tag, and tries each configured key with the fixed
// AAD. Returned errors never include ciphertext or plaintext material.
func (c *KeyCipher) Decrypt(encoded string) (string, error) {
	if c == nil || len(c.keys) == 0 {
		return "", ErrKeyDecryptFailed
	}
	if !strings.HasPrefix(encoded, EncryptedKeyPrefix) {
		return "", ErrKeyDecryptFailed
	}
	b64 := strings.TrimPrefix(encoded, EncryptedKeyPrefix)
	if b64 == "" {
		return "", ErrKeyDecryptFailed
	}
	raw, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return "", ErrKeyDecryptFailed
	}
	if len(raw) < gcmNonceSize+gcmTagSize || len(raw) > maxEncryptedPayloadBytes {
		return "", ErrKeyDecryptFailed
	}
	nonce := raw[:gcmNonceSize]
	ctAndTag := raw[gcmNonceSize:]
	aad := []byte(EncryptedKeyAAD)

	for _, key := range c.keys {
		block, err := aes.NewCipher(key)
		if err != nil {
			continue
		}
		gcm, err := cipher.NewGCM(block)
		if err != nil {
			continue
		}
		plain, err := gcm.Open(nil, nonce, ctAndTag, aad)
		if err != nil {
			continue
		}
		if !utf8.Valid(plain) {
			return "", ErrKeyDecryptFailed
		}
		return string(plain), nil
	}
	return "", ErrKeyDecryptFailed
}

// Encrypt encrypts plaintext with a standard Base64-encoded 32-byte AES-256
// key using a fresh 12-byte random IV and the fixed AAD. Intended for tests
// and integration tooling.
func Encrypt(b64Key, plaintext string) (string, error) {
	key, err := base64.StdEncoding.DecodeString(strings.TrimSpace(b64Key))
	if err != nil || len(key) != aes256KeySize {
		return "", errors.New("externalsync: encryption key must be standard base64 encoding of 32 bytes")
	}
	return EncryptWithAAD(key, plaintext, []byte(EncryptedKeyAAD))
}

// EncryptWithAAD encrypts plaintext using raw 32-byte key bytes and caller AAD.
func EncryptWithAAD(key []byte, plaintext string, aad []byte) (string, error) {
	if len(key) != aes256KeySize {
		return "", fmt.Errorf("externalsync: key must be %d bytes", aes256KeySize)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcmNonceSize)
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", err
	}
	sealed := gcm.Seal(nonce, nonce, []byte(plaintext), aad)
	return EncryptedKeyPrefix + base64.StdEncoding.EncodeToString(sealed), nil
}
