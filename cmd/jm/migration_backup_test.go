package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/go-hobby/jm/internal/backupcrypto"
)

func TestMigrationBackupEnvelopeRoundTrip(t *testing.T) {
	directory := t.TempDir()
	keyFile := filepath.Join(directory, "backup.key")
	key := make([]byte, 32)
	for index := range key {
		key[index] = byte(index + 1)
	}
	if err := os.WriteFile(keyFile, []byte(fmtHex(key)), 0o600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(directory, "task.jsonl")
	original := []byte("{\"table\":\"users\",\"operation\":\"encrypt\"}\n")
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatal(err)
	}
	encrypted, err := sealMigrationBackupWithKey(path, keyFile)
	if err != nil {
		t.Fatal(err)
	}
	if encrypted != path+".jmenc" {
		t.Fatalf("encrypted path = %q", encrypted)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("plaintext backup still exists: %v", err)
	}
	materialized, cleanup, err := materializeMigrationBackupWithKeys(encrypted, keyFile, "")
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	got, err := os.ReadFile(materialized)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(original) {
		t.Fatalf("materialized backup = %q", got)
	}
	if _, err := backupcrypto.LoadMasterKey(keyFile); err != nil {
		t.Fatal(err)
	}
}

func fmtHex(value []byte) string {
	const digits = "0123456789abcdef"
	result := make([]byte, 0, len(value)*2)
	for _, item := range value {
		result = append(result, digits[item>>4], digits[item&0x0f])
	}
	return string(result)
}
