package audit

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"os"
	"strings"
)

type valueCipher struct{ aead cipher.AEAD }

func newValueCipher(keyText string) (*valueCipher, error) {
	keyText = strings.TrimSpace(keyText)
	if keyText == "" {
		return nil, nil
	}
	var key []byte
	var err error
	if decoded, decodeErr := hex.DecodeString(keyText); decodeErr == nil && len(decoded) == 32 {
		key = decoded
	} else if decoded, decodeErr := base64.StdEncoding.DecodeString(keyText); decodeErr == nil && len(decoded) == 32 {
		key = decoded
	} else {
		err = fmt.Errorf("JM_AUDIT_ENCRYPTION_KEY must be 32-byte hex or base64")
	}
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &valueCipher{aead: aead}, nil
}

func auditValueCiphersFromEnv() ([]*valueCipher, error) {
	keyTexts := make([]string, 0, 4)
	keyTexts = append(keyTexts, strings.TrimSpace(os.Getenv("JM_AUDIT_ENCRYPTION_KEY")))
	for _, keyText := range strings.Split(os.Getenv("JM_AUDIT_ENCRYPTION_OLD_KEYS"), ",") {
		keyTexts = append(keyTexts, strings.TrimSpace(keyText))
	}
	ciphers := make([]*valueCipher, 0, len(keyTexts))
	for _, keyText := range keyTexts {
		if keyText == "" {
			continue
		}
		cipher, err := newValueCipher(keyText)
		if err != nil {
			return nil, err
		}
		ciphers = append(ciphers, cipher)
	}
	return ciphers, nil
}

func (c *valueCipher) encrypt(value string) (string, error) {
	if c == nil || value == "" {
		return value, nil
	}
	nonce := make([]byte, c.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	sealed := c.aead.Seal(nonce, nonce, []byte(value), []byte("jm-audit-v1"))
	return "enc:v1:" + base64.StdEncoding.EncodeToString(sealed), nil
}

func (c *valueCipher) decrypt(value string) (string, error) {
	if c == nil || !strings.HasPrefix(value, "enc:v1:") {
		return value, nil
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(value, "enc:v1:"))
	if err != nil || len(raw) < c.aead.NonceSize() {
		return "", fmt.Errorf("invalid encrypted audit value")
	}
	nonce := raw[:c.aead.NonceSize()]
	plain, err := c.aead.Open(nil, nonce, raw[c.aead.NonceSize():], []byte("jm-audit-v1"))
	return string(plain), err
}

// DecryptAuditValue decrypts a database value produced with JM_AUDIT_ENCRYPTION_KEY.
func DecryptAuditValue(keyText, value string) (string, error) {
	c, err := newValueCipher(keyText)
	if err != nil {
		return "", err
	}
	if c == nil {
		return "", fmt.Errorf("audit encryption key is required")
	}
	return c.decrypt(value)
}

// DecryptAuditValueWithKeyRing tries the current key followed by configured
// historical keys. This keeps field recovery records readable during rotation.
func DecryptAuditValueWithKeyRing(keyTexts []string, value string) (string, error) {
	var lastErr error
	for _, keyText := range keyTexts {
		c, err := newValueCipher(keyText)
		if err != nil {
			return "", err
		}
		if c == nil {
			continue
		}
		plain, err := c.decrypt(value)
		if err == nil {
			return plain, nil
		}
		lastErr = err
	}
	if lastErr == nil {
		return "", fmt.Errorf("audit encryption key is required")
	}
	return "", fmt.Errorf("no configured audit key could decrypt the value: %w", lastErr)
}
