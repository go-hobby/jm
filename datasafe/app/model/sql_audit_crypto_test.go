package model

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"testing"
)

func encryptSQLAuditTestValue(t *testing.T, key []byte, plain string) string {
	t.Helper()
	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		t.Fatal(err)
	}
	sealed := aead.Seal(nonce, nonce, []byte(plain), []byte("jm-audit-v1"))
	return "enc:v1:" + base64.StdEncoding.EncodeToString(sealed)
}

func TestDecryptSQLAuditRows(t *testing.T) {
	key := []byte("0123456789abcdef0123456789abcdef")
	t.Setenv("JM_AUDIT_ENCRYPTION_KEY", hex.EncodeToString(key))
	t.Setenv("JM_AUDIT_SQL_ENCRYPTION", "1")
	original := "SELECT * FROM users WHERE email='hidden@example.com'"
	executed := "SELECT * FROM users WHERE email='masked***'"
	rows := []SQLAuditRecord{{
		OriginalSQL: encryptSQLAuditTestValue(t, key, original),
		ExecutedSQL: encryptSQLAuditTestValue(t, key, executed),
	}}
	if !SQLAuditEncryptionEnabled() {
		t.Fatal("SQL audit encryption should be enabled")
	}
	if err := decryptSQLAuditRows(rows); err != nil {
		t.Fatal(err)
	}
	if rows[0].OriginalSQL != original || rows[0].ExecutedSQL != executed {
		t.Fatalf("decrypted SQL = %q / %q", rows[0].OriginalSQL, rows[0].ExecutedSQL)
	}
}

func TestDecryptSQLAuditRowsRequiresKeyOnlyForCiphertext(t *testing.T) {
	t.Setenv("JM_AUDIT_ENCRYPTION_KEY", "")
	plain := []SQLAuditRecord{{OriginalSQL: "SELECT 1", ExecutedSQL: "SELECT 1"}}
	if err := decryptSQLAuditRows(plain); err != nil {
		t.Fatalf("plaintext rows should remain readable: %v", err)
	}
	encrypted := []SQLAuditRecord{{OriginalSQL: "enc:v1:invalid"}}
	if err := decryptSQLAuditRows(encrypted); err == nil {
		t.Fatal("encrypted row should require an encryption key")
	}
}

func TestDecryptSQLAuditRowsSupportsKeyRotation(t *testing.T) {
	oldKey := []byte("0123456789abcdef0123456789abcdef")
	newKey := []byte("abcdef0123456789abcdef0123456789")
	t.Setenv("JM_AUDIT_ENCRYPTION_KEY", hex.EncodeToString(newKey))
	t.Setenv("JM_AUDIT_ENCRYPTION_OLD_KEYS", hex.EncodeToString(oldKey))
	rows := []SQLAuditRecord{{
		OriginalSQL: encryptSQLAuditTestValue(t, oldKey, "SELECT 1"),
		ExecutedSQL: encryptSQLAuditTestValue(t, newKey, "SELECT 1"),
	}}
	if err := decryptSQLAuditRows(rows); err != nil {
		t.Fatal(err)
	}
	if rows[0].OriginalSQL != "SELECT 1" || rows[0].ExecutedSQL != "SELECT 1" {
		t.Fatalf("rotated key decryption failed: %+v", rows[0])
	}
}
