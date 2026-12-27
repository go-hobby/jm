package tlsmanager

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestGenerateSelfSignedAndValidate(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("JM_TLS_MANAGED_DIR", dir)
	t.Setenv("JM_TLS_CA_CERT", filepath.Join(dir, "missing-ca.crt"))
	t.Setenv("JM_TLS_CA_KEY", filepath.Join(dir, "missing-ca.key"))
	generated, err := Generate("frontend-test", "jm frontend", []string{"127.0.0.1", "localhost", "jm.local"}, 30)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = RemoveManaged(generated.CertPath, generated.KeyPath, generated.CAPath) })
	if generated.CertPath == "" || generated.KeyPath == "" || generated.CAPath == "" {
		t.Fatalf("incomplete generated paths: %+v", generated)
	}
	if generated.Info.Subject != generated.Info.Issuer || !strings.Contains(generated.Info.Subject, "jm frontend") {
		t.Fatalf("unexpected self-signed metadata: %+v", generated.Info)
	}
	if !strings.Contains(generated.Info.SANs, "127.0.0.1") || !strings.Contains(generated.Info.SANs, "jm.local") {
		t.Fatalf("SANs missing values: %q", generated.Info.SANs)
	}
	if IsExpired(generated.Info) {
		t.Fatal("fresh certificate reported expired")
	}
	info, err := os.Stat(generated.KeyPath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("private key permissions = %o, want 600", info.Mode().Perm())
	}
}

func TestGenerateSignedByInternalCA(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("JM_TLS_MANAGED_DIR", filepath.Join(dir, "managed"))
	caKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	caTemplate := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "JM Test CA"},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(24 * time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTemplate, caTemplate, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	caCertPath := filepath.Join(dir, "ca.crt")
	caKeyPath := filepath.Join(dir, "ca.key")
	if err := os.WriteFile(caCertPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER}), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(caKeyPath, pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(caKey)}), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("JM_TLS_CA_CERT", caCertPath)
	t.Setenv("JM_TLS_CA_KEY", caKeyPath)
	generated, err := Generate("frontend-ca", "jm frontend", []string{"192.168.0.34", "jm"}, 30)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(generated.Info.Issuer, "JM Test CA") {
		t.Fatalf("issuer = %q, want JM Test CA", generated.Info.Issuer)
	}
	if generated.Info.Subject == generated.Info.Issuer {
		t.Fatal("generated certificate was self-signed instead of CA-signed")
	}
	if len(ValidateManagedCA(t, generated.CAPath)) == 0 {
		t.Fatal("managed CA file is empty")
	}
}

func ValidateManagedCA(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestSavePEMRejectsMismatchedKey(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("JM_TLS_MANAGED_DIR", dir)
	t.Setenv("JM_TLS_CA_CERT", filepath.Join(dir, "missing-ca.crt"))
	t.Setenv("JM_TLS_CA_KEY", filepath.Join(dir, "missing-ca.key"))
	first, err := Generate("first", "first", []string{"localhost"}, 10)
	if err != nil {
		t.Fatal(err)
	}
	second, err := Generate("second", "second", []string{"localhost"}, 10)
	if err != nil {
		t.Fatal(err)
	}
	certPEM, _ := os.ReadFile(first.CertPath)
	keyPEM, _ := os.ReadFile(second.KeyPath)
	if _, err := SavePEM("mismatch", certPEM, keyPEM, nil); err == nil || !strings.Contains(err.Error(), "do not match") {
		t.Fatalf("mismatched key error = %v", err)
	}
}

func TestMinTLSVersion(t *testing.T) {
	for input, want := range map[string]uint16{"": 0x0303, "TLSv1.2": 0x0303, "TLSv1.3": 0x0304, "1.3": 0x0304} {
		got, err := MinTLSVersion(input)
		if err != nil || got != want {
			t.Fatalf("MinTLSVersion(%q) = 0x%x, %v, want 0x%x", input, got, err, want)
		}
	}
	if _, err := MinTLSVersion("TLSv1.0"); err == nil {
		t.Fatal("TLS 1.0 must be rejected")
	}
}
