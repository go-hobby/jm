package backupcrypto

import (
	"bytes"
	"crypto/rand"
	"io"
	"testing"
)

func TestEnvelopeRoundTripAndTamperDetection(t *testing.T) {
	master := make([]byte, 32)
	if _, err := rand.Read(master); err != nil {
		t.Fatal(err)
	}
	plain := make([]byte, chunkSize+123)
	if _, err := rand.Read(plain); err != nil {
		t.Fatal(err)
	}
	var encrypted bytes.Buffer
	if err := Encrypt(&encrypted, bytes.NewReader(plain), master); err != nil {
		t.Fatal(err)
	}
	var decrypted bytes.Buffer
	if err := Decrypt(&decrypted, bytes.NewReader(encrypted.Bytes()), [][]byte{master}); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(decrypted.Bytes(), plain) {
		t.Fatal("round trip content mismatch")
	}

	tampered := append([]byte(nil), encrypted.Bytes()...)
	tampered[len(tampered)-1] ^= 1
	if err := Decrypt(io.Discard, bytes.NewReader(tampered), [][]byte{master}); err == nil {
		t.Fatal("tampered backup was accepted")
	}
}

func TestEnvelopeRejectsTruncatedInput(t *testing.T) {
	master := bytes.Repeat([]byte{7}, 32)
	var encrypted bytes.Buffer
	if err := Encrypt(&encrypted, bytes.NewReader([]byte("backup")), master); err != nil {
		t.Fatal(err)
	}
	if err := Decrypt(io.Discard, bytes.NewReader(encrypted.Bytes()[:encrypted.Len()-1]), [][]byte{master}); err == nil {
		t.Fatal("truncated backup was accepted")
	}
}

func TestMasterKeyFormatsRotateByKeyID(t *testing.T) {
	oldKey := bytes.Repeat([]byte{1}, 32)
	newKey := bytes.Repeat([]byte{2}, 32)
	var encrypted bytes.Buffer
	if err := Encrypt(&encrypted, bytes.NewReader([]byte("backup")), oldKey); err != nil {
		t.Fatal(err)
	}
	if err := Decrypt(io.Discard, bytes.NewReader(encrypted.Bytes()), [][]byte{newKey}); err == nil {
		t.Fatal("new key unexpectedly decrypted old backup")
	}
	if err := Decrypt(io.Discard, bytes.NewReader(encrypted.Bytes()), [][]byte{newKey, oldKey}); err != nil {
		t.Fatalf("old key in key ring did not decrypt backup: %v", err)
	}
}
