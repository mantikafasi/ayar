package store

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Box encrypts values at rest with AES-256-GCM. Each value is bound to where
// it is stored (its "context"), so a ciphertext can't be copied to another
// app or key and still open.
type Box struct{ aead cipher.AEAD }

// NewBox makes a Box from a 32-byte key.
func NewBox(key []byte) (*Box, error) {
	if len(key) != 32 {
		return nil, fmt.Errorf("secret key must be 32 bytes, got %d", len(key))
	}
	b, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	a, err := cipher.NewGCM(b)
	if err != nil {
		return nil, err
	}
	return &Box{aead: a}, nil
}

// ParseKey decodes a key written as base64 (standard or URL alphabet) or hex.
func ParseKey(s string) ([]byte, error) {
	s = strings.TrimSpace(s)
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.URLEncoding, base64.RawStdEncoding, base64.RawURLEncoding} {
		if b, err := enc.DecodeString(s); err == nil && len(b) == 32 {
			return b, nil
		}
	}
	if len(s) == 64 {
		var b [32]byte
		if _, err := fmt.Sscanf(s, "%x", &b); err == nil {
			return b[:], nil
		}
	}
	return nil, errors.New("secret key must be 32 bytes, written as base64 or 64 hex digits (make one with `ayar keygen`)")
}

// NewKey returns a fresh random key, base64 encoded.
func NewKey() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.StdEncoding.EncodeToString(b)
}

// LoadOrCreateKey reads the key file, creating it (mode 0600) when missing.
func LoadOrCreateKey(path string) ([]byte, bool, error) {
	data, err := os.ReadFile(path)
	if err == nil {
		k, err := ParseKey(string(data))
		return k, false, err
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, false, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, false, err
	}
	k := NewKey()
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, false, err
	}
	if _, err := f.WriteString(k + "\n"); err != nil {
		f.Close()
		return nil, false, err
	}
	if err := f.Close(); err != nil {
		return nil, false, err
	}
	b, err := ParseKey(k)
	return b, true, err
}

// Seal encrypts plain for a context and returns base64 text.
func (b *Box) Seal(context string, plain []byte) string {
	nonce := make([]byte, b.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		panic(err)
	}
	out := b.aead.Seal(nonce, nonce, plain, []byte(context))
	return base64.StdEncoding.EncodeToString(out)
}

// ErrSecretKey means a stored value could not be decrypted: the server runs
// with a different secret key than the one the value was written with.
var ErrSecretKey = errors.New("can't decrypt a stored secret: the secret key differs from the one it was saved with")

// Open decrypts text made by Seal for the same context.
func (b *Box) Open(context, text string) ([]byte, error) {
	raw, err := base64.StdEncoding.DecodeString(text)
	if err != nil || len(raw) < b.aead.NonceSize() {
		return nil, ErrSecretKey
	}
	n := b.aead.NonceSize()
	out, err := b.aead.Open(nil, raw[:n], raw[n:], []byte(context))
	if err != nil {
		return nil, ErrSecretKey
	}
	return out, nil
}

// SetBox turns on encryption of secret values. Call it before serving.
func (s *Store) SetBox(b *Box) { s.box = b }

// Encrypting reports whether secrets are encrypted at rest.
func (s *Store) Encrypting() bool { return s.box != nil }

func settingCtx(app, scope, key string) string {
	return "setting\x00" + app + "\x00" + scope + "\x00" + key
}

// seal encrypts a value when a box is set; enc says whether it did.
func (s *Store) seal(ctx string, v []byte) (string, int) {
	if s.box == nil || v == nil {
		return string(v), 0
	}
	return s.box.Seal(ctx, v), 1
}

func (s *Store) open(ctx, v string, enc int) ([]byte, error) {
	if enc == 0 {
		return []byte(v), nil
	}
	if s.box == nil {
		return nil, errors.New("a stored secret is encrypted but the server has no secret key (set AYAR_SECRET_KEY or restore secret.key)")
	}
	return s.box.Open(ctx, v)
}
