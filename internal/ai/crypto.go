package ai

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"fmt"
	"io"
)

// deriveKey folds the deployment's encryption key into an AES-256 key under a
// domain-separation prefix, the same construction the remote-IMAP import uses
// for its stored passwords: two features that share the deployment key must
// not be able to decrypt each other's bytes.
func deriveKey(encryptionKey string) []byte {
	sum := sha256.Sum256([]byte("linchange/ai-config/v1" + encryptionKey))
	return sum[:]
}

func seal(key []byte, secret string) ([]byte, error) {
	gcm, err := newGCM(key)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, fmt.Errorf("ai: generating the seal nonce: %w", err)
	}
	return gcm.Seal(nonce, nonce, []byte(secret), nil), nil
}

func open(key []byte, sealed []byte) (string, error) {
	gcm, err := newGCM(key)
	if err != nil {
		return "", err
	}
	ns := gcm.NonceSize()
	if len(sealed) < ns {
		return "", fmt.Errorf("ai: the stored API key is too short")
	}
	plain, err := gcm.Open(nil, sealed[:ns], sealed[ns:], nil)
	if err != nil {
		return "", fmt.Errorf("ai: decrypting the API key: %w", err)
	}
	return string(plain), nil
}

func newGCM(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}
