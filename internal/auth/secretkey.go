package auth

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"strings"
)

const (
	secretKeyLen  = 32
	sealedVersion = 0x01
)

// ErrSealedInvalid reports a sealed value that cannot be opened: unknown
// version, another key, other associated data or damaged bytes.
var ErrSealedInvalid = errors.New("sealed value cannot be opened")

// SecretKey is the instance's secret key. Sealing and MACs use separate
// subkeys derived from it.
type SecretKey struct {
	aead   cipher.AEAD
	macKey []byte
}

// ParseSecretKey reads a key of 32 bytes in standard base64, optionally followed
// by one newline. Errors never repeat the input.
func ParseSecretKey(b []byte) (*SecretKey, error) {
	text := strings.TrimSuffix(strings.TrimSuffix(string(b), "\n"), "\r")
	key, err := base64.StdEncoding.DecodeString(text)
	if err != nil || len(key) != secretKeyLen {
		return nil, errors.New("SECRET_KEY_FILE: the key must be 32 bytes, base64")
	}
	block, err := aes.NewCipher(subkey(key, "yalkos totp secret"))
	if err != nil {
		return nil, fmt.Errorf("SECRET_KEY_FILE: %w", err)
	}
	aead, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil, fmt.Errorf("SECRET_KEY_FILE: %w", err)
	}
	return &SecretKey{aead: aead, macKey: subkey(key, "yalkos recovery code")}, nil
}

// ReadSecretKey reads the key from a file in the ParseSecretKey format.
func ReadSecretKey(path string) (*SecretKey, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("SECRET_KEY_FILE: %w", err)
	}
	return ParseSecretKey(b)
}

func subkey(key []byte, info string) []byte {
	// HKDF fails only for an output far longer than this.
	out, _ := hkdf.Key(sha256.New, key, nil, info, secretKeyLen)
	return out
}

// Seal encrypts plain with AES-256-GCM and binds it to ad. The result is the
// version byte, the 12-byte random nonce, then the ciphertext with its tag.
func (k *SecretKey) Seal(plain, ad []byte) []byte {
	// The AEAD generates the nonce and puts it before the ciphertext.
	return k.aead.Seal([]byte{sealedVersion}, nil, plain, ad)
}

// Open returns the plaintext of a value made by Seal with the same key and ad,
// or ErrSealedInvalid.
func (k *SecretKey) Open(sealed, ad []byte) ([]byte, error) {
	if len(sealed) == 0 || sealed[0] != sealedVersion {
		return nil, ErrSealedInvalid
	}
	plain, err := k.aead.Open(nil, nil, sealed[1:], ad)
	if err != nil {
		return nil, ErrSealedInvalid
	}
	return plain, nil
}

// MAC returns the HMAC-SHA256 of data, for storing secrets too short to be
// hashed without a key.
func (k *SecretKey) MAC(data []byte) []byte {
	h := hmac.New(sha256.New, k.macKey)
	_, _ = h.Write(data)
	return h.Sum(nil)
}

// randBytes returns n bytes from crypto/rand.
func randBytes(n int) []byte {
	b := make([]byte, n)
	_, _ = rand.Read(b) // crypto/rand never fails on supported platforms
	return b
}
