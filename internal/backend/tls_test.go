package backend

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/go-hobby/jm/internal/config"
)

func TestSourceTLSConfigUsesCertificateAuthority(t *testing.T) {
	caCert, caKey, caPEM := testCertificateAuthority(t)
	leafKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	leafTemplate := &x509.Certificate{
		SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "db.example"},
		DNSNames: []string{"db.example"}, NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTemplate, caCert, &leafKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(leafDER)
	if err != nil {
		t.Fatal(err)
	}
	caFile := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(caFile, caPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	configured, err := sourceTLSConfig(config.Source{
		Address: "db.example:3306", TLS: true, CAPath: caFile, TLSVersion: "TLSv1.2",
	})
	if err != nil {
		t.Fatal(err)
	}
	if configured.ServerName != "db.example" || configured.MinVersion != tls.VersionTLS12 ||
		configured.MaxVersion != tls.VersionTLS12 || configured.RootCAs == nil {
		t.Fatalf("unexpected TLS config: %+v", configured)
	}
	if _, err := leaf.Verify(x509.VerifyOptions{Roots: configured.RootCAs, DNSName: "db.example"}); err != nil {
		t.Fatalf("leaf certificate did not validate against configured CA: %v", err)
	}
	if _, err := sourceTLSConfig(config.Source{Address: "db.example:3306", TLS: true}); err != nil {
		t.Fatalf("system-root TLS config failed: %v", err)
	}
	if _, err := sourceTLSConfig(config.Source{Address: "db.example:3306", CAPath: filepath.Join(t.TempDir(), "missing.pem")}); err == nil {
		t.Fatal("missing CA file was accepted")
	}
}

func TestPostgresTLSConfigModes(t *testing.T) {
	caCert, caKey, caPEM := testCertificateAuthority(t)
	dir := t.TempDir()
	caFile := filepath.Join(dir, "pg-ca.pem")
	if err := os.WriteFile(caFile, caPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	verify, err := sourceTLSConfigPostgres(config.Source{
		Address: "db.example:5432", SSLMode: "verify-full", CAPath: caFile,
	})
	if err != nil {
		t.Fatal(err)
	}
	if verify.ServerName != "db.example" || verify.RootCAs == nil || verify.InsecureSkipVerify {
		t.Fatalf("verify-full TLS config = %+v", verify)
	}
	require, err := sourceTLSConfigPostgres(config.Source{
		Address: "db.example:5432", SSLMode: "require",
	})
	if err != nil || require == nil || !require.InsecureSkipVerify {
		t.Fatalf("require TLS config = %+v, %v", require, err)
	}
	disabled, err := sourceTLSConfigPostgres(config.Source{
		Address: "db.example:5432", SSLMode: "disable",
	})
	if err != nil || disabled != nil {
		t.Fatalf("disabled TLS config = %+v, %v", disabled, err)
	}
	clientKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	clientDER, err := x509.CreateCertificate(rand.Reader, &x509.Certificate{
		SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "jm_backend"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}, caCert, &clientKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	clientCertFile := filepath.Join(dir, "client.crt")
	clientKeyFile := filepath.Join(dir, "client.key")
	if err := os.WriteFile(clientCertFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: clientDER}), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(clientKeyFile, pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(clientKey)}), 0o600); err != nil {
		t.Fatal(err)
	}
	mtls, err := sourceTLSConfigPostgres(config.Source{
		Address: "db.example:5432", SSLMode: "verify-full", CAPath: caFile,
		CertPath: clientCertFile, KeyPath: clientKeyFile,
	})
	if err != nil || mtls == nil || len(mtls.Certificates) != 1 {
		t.Fatalf("PostgreSQL mTLS config = %+v, %v", mtls, err)
	}
	if _, err := sourceTLSConfigPostgres(config.Source{
		Address: "db.example:5432", SSLMode: "verify-full", CAPath: caFile, CertPath: clientCertFile,
	}); err == nil {
		t.Fatal("client certificate without private key was accepted")
	}
}

func testCertificateAuthority(t *testing.T) (*x509.Certificate, *rsa.PrivateKey, []byte) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "JM Test CA"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour),
		KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageCRLSign, BasicConstraintsValid: true, IsCA: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	certificate, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return certificate, key, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}
