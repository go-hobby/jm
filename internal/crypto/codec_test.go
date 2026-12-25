package crypto

import (
	"encoding/base64"
	"os"
	"strconv"
	"strings"
	"testing"
)

func TestJavaVectors(t *testing.T) {
	data, err := os.ReadFile("../../test/encrypt/golden.tsv")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	if len(lines) != 56 {
		t.Fatal(len(lines))
	}
	for i, line := range lines {
		parts := strings.Split(line, "\t")
		if len(parts) != 4 {
			t.Fatalf("malformed vector %d", i+1)
		}
		k := "0123456789abcdef"
		p := map[string]string{"aes-key-value": k, "rc4-key-value": k, "sm4-key": k, "sm4-iv": k, "sm4-mode": "CBC", "sm4-padding": "PKCS5Padding"}
		if parts[0] == "SM4-A" {
			p["sm4-mode"] = "ECB"
			p["sm4-padding"] = "PKCS7Padding"
		}
		c, err := New(parts[0], p)
		if err != nil {
			t.Fatal(err)
		}
		plain, err := base64.StdEncoding.DecodeString(parts[1])
		if err != nil {
			t.Fatal(err)
		}
		if parts[3] != strconv.Itoa(len(plain)) {
			t.Fatalf("length mismatch %d", i+1)
		}
		if c.Encrypt(string(plain)) != parts[2] {
			t.Errorf("encrypt line %d", i+1)
		}
		got, err := c.Decrypt(parts[2])
		if err != nil || got != string(plain) {
			t.Errorf("decrypt line %d: %v", i+1, err)
		}
	}
}
