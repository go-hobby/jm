package model

import (
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"os"
	"strconv"
	"strings"
)

type sqlAuditValueCipher struct{ aead cipher.AEAD }

// SQLAuditEncryptionEnabled reports whether SQL text is stored as enc:v1:
// ciphertext. Metadata remains searchable while SQL content is decrypted by
// the authenticated management API before it is returned to an administrator.
func SQLAuditEncryptionEnabled() bool {
	enabled, err := strconv.ParseBool(strings.TrimSpace(os.Getenv("JM_AUDIT_SQL_ENCRYPTION")))
	return err == nil && enabled
}

func newSQLAuditValueCipher(keyText string) (*sqlAuditValueCipher, error) {
	keyText = strings.TrimSpace(keyText)
	if keyText == "" {
		return nil, fmt.Errorf("JM_AUDIT_ENCRYPTION_KEY is required for encrypted SQL audit content")
	}
	var key []byte
	if decoded, err := hex.DecodeString(keyText); err == nil && len(decoded) == 32 {
		key = decoded
	} else if decoded, err := base64.StdEncoding.DecodeString(keyText); err == nil && len(decoded) == 32 {
		key = decoded
	} else {
		return nil, fmt.Errorf("JM_AUDIT_ENCRYPTION_KEY must be 32-byte hex or base64")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &sqlAuditValueCipher{aead: aead}, nil
}

func (c *sqlAuditValueCipher) decrypt(value string) (string, error) {
	if !strings.HasPrefix(value, "enc:v1:") {
		return value, nil
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(value, "enc:v1:"))
	if err != nil || len(raw) < c.aead.NonceSize() {
		return "", fmt.Errorf("invalid encrypted SQL audit value")
	}
	nonce := raw[:c.aead.NonceSize()]
	plain, err := c.aead.Open(nil, nonce, raw[c.aead.NonceSize():], []byte("jm-audit-v1"))
	if err != nil {
		return "", fmt.Errorf("decrypt SQL audit value: %w", err)
	}
	return string(plain), nil
}

func decryptSQLAuditRows(rows []SQLAuditRecord) error {
	keyTexts := make([]string, 0, 4)
	keyTexts = append(keyTexts, strings.TrimSpace(os.Getenv("JM_AUDIT_ENCRYPTION_KEY")))
	for _, key := range strings.Split(os.Getenv("JM_AUDIT_ENCRYPTION_OLD_KEYS"), ",") {
		keyTexts = append(keyTexts, strings.TrimSpace(key))
	}
	decryptors := make([]*sqlAuditValueCipher, 0, len(keyTexts))
	for _, key := range keyTexts {
		if key == "" {
			continue
		}
		decryptor, err := newSQLAuditValueCipher(key)
		if err != nil {
			return err
		}
		decryptors = append(decryptors, decryptor)
	}
	for index := range rows {
		for _, field := range []*string{&rows[index].OriginalSQL, &rows[index].ExecutedSQL} {
			if !strings.HasPrefix(*field, "enc:v1:") {
				continue
			}
			if len(decryptors) == 0 {
				return fmt.Errorf("JM_AUDIT_ENCRYPTION_KEY is required to read encrypted SQL audit content")
			}
			var plain string
			var decryptErr error
			for _, decryptor := range decryptors {
				plain, decryptErr = decryptor.decrypt(*field)
				if decryptErr == nil {
					break
				}
			}
			if decryptErr != nil {
				return fmt.Errorf("no configured audit key could decrypt SQL content: %w", decryptErr)
			}
			*field = plain
		}
	}
	return nil
}
