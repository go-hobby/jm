package audit

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRotateAuditValueAndSpool(t *testing.T) {
	oldKey := "00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff"
	newKey := "ffeeddccbbaa99887766554433221100ffeeddccbbaa99887766554433221100"
	oldCipher, err := newValueCipher(oldKey)
	if err != nil {
		t.Fatal(err)
	}
	newCipher, err := newValueCipher(newKey)
	if err != nil {
		t.Fatal(err)
	}
	ciphers := []*valueCipher{newCipher, oldCipher}
	oldValue, err := oldCipher.encrypt("13800138000")
	if err != nil {
		t.Fatal(err)
	}
	rotated, changed, err := rotateAuditValue(oldValue, newCipher, ciphers)
	if err != nil || !changed {
		t.Fatalf("rotateAuditValue changed=%v err=%v", changed, err)
	}
	plain, err := newCipher.decrypt(rotated)
	if err != nil || plain != "13800138000" {
		t.Fatalf("rotated value plain=%q err=%v", plain, err)
	}

	directory := t.TempDir()
	oldSpool, err := oldCipher.encrypt(`[{"SQL":{"OriginalSQL":"SELECT 1"}}]`)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(directory, "0001.spool")
	if err := os.WriteFile(path, []byte(oldSpool), 0o600); err != nil {
		t.Fatal(err)
	}
	count, err := rotateSpoolFiles(directory, newCipher, ciphers)
	if err != nil || count != 1 {
		t.Fatalf("rotate spool count=%d err=%v", count, err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(raw), "enc:v1:") {
		t.Fatal("rotated spool is not encrypted")
	}
	if _, err := newCipher.decrypt(string(raw)); err != nil {
		t.Fatalf("rotated spool cannot be decrypted with new key: %v", err)
	}
}
