package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	mysqldriver "github.com/go-sql-driver/mysql"

	"data-safe/app/global/variable"
)

func TestDataSafeReportEndpoint(t *testing.T) {
	for listen, want := range map[string]string{
		":8089":           "http://127.0.0.1:8089/admin/report",
		"0.0.0.0:18089":   "http://127.0.0.1:18089/admin/report",
		"127.0.0.1:8089":  "http://127.0.0.1:8089/admin/report",
		"[::1]:8089":      "http://[::1]:8089/admin/report",
		"localhost:18089": "http://localhost:18089/admin/report",
		"[::]:18089":      "http://127.0.0.1:18089/admin/report",
	} {
		if got := dataSafeReportEndpoint(listen); got != want {
			t.Errorf("dataSafeReportEndpoint(%q) = %q, want %q", listen, got, want)
		}
	}
}

func TestDataSafeReportEndpointTLS(t *testing.T) {
	if got := dataSafeReportEndpointTLS(":8089", true); got != "https://127.0.0.1:8089/admin/report" {
		t.Fatalf("TLS report endpoint = %q", got)
	}
	if got := dataSafeReportEndpointTLS("[::]:18089", true); got != "https://127.0.0.1:18089/admin/report" {
		t.Fatalf("TLS IPv6 wildcard report endpoint = %q", got)
	}
}

func TestApplyDataSafeDSNWithCertificate(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "DataSafe Test CA"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour),
		KeyUsage: x509.KeyUsageCertSign, BasicConstraintsValid: true, IsCA: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	caPath := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(caPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	previousConf := variable.Conf
	variable.Conf = map[string]string{
		"username": "icc", "password": "secret", "hostname": "db.example", "port": "3506",
		"dbname": "ss_config", "mysql_tls_ca_file": caPath, "mysql_tls_version": "TLSv1.2",
	}
	t.Cleanup(func() { variable.Conf = previousConf })
	t.Setenv("JM_NATIVE_CONFIG_SOURCE", "")
	t.Setenv("JM_DATASAFE_DSN", "")
	if err := os.Unsetenv("JM_DATASAFE_DSN"); err != nil {
		t.Fatal(err)
	}
	if err := applyDataSafeDSN(); err != nil {
		t.Fatal(err)
	}
	dsn := os.Getenv("JM_DATASAFE_DSN")
	config, err := mysqldriver.ParseDSN(dsn)
	if err != nil {
		t.Fatal(err)
	}
	if config.TLSConfig == "" || config.Timeout != 5*time.Second || config.ReadTimeout != 5*time.Second ||
		config.WriteTimeout != 5*time.Second || !strings.Contains(config.FormatDSN(), "charset=utf8mb4") {
		t.Fatalf("TLS DSN was not constructed correctly: %+v", config)
	}
	delete(variable.Conf, "mysql_tls_ca_file")
	delete(variable.Conf, "mysql_tls_version")
	if err := os.Unsetenv("JM_DATASAFE_DSN"); err != nil {
		t.Fatal(err)
	}
	if err := applyDataSafeDSN(); err != nil {
		t.Fatal(err)
	}
	plainConfig, err := mysqldriver.ParseDSN(os.Getenv("JM_DATASAFE_DSN"))
	if err != nil {
		t.Fatal(err)
	}
	if plainConfig.TLSConfig != "" || !strings.Contains(plainConfig.FormatDSN(), "charset=utf8mb4") {
		t.Fatalf("non-TLS DSN was not constructed correctly: %+v", plainConfig)
	}
}
