// Package tlsmanager generates, validates and stores TLS certificates used by
// the jm MySQL proxy frontend listener. DataSafe management TLS remains
// controlled by the process environment and CLI flags.
package tlsmanager

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

type Info struct {
	Subject     string
	Issuer      string
	SANs        string
	Fingerprint string
	NotBefore   int64
	NotAfter    int64
	DNSNames    []string
	IPAddresses []string
}

type Generated struct {
	CertPath string
	KeyPath  string
	CAPath   string
	Info     Info
}

var managedNamePattern = regexp.MustCompile(`[^a-zA-Z0-9._-]+`)

func ManagedDir() string {
	if value := strings.TrimSpace(os.Getenv("JM_TLS_MANAGED_DIR")); value != "" {
		return value
	}
	return "/etc/jm/tls/managed"
}

func envOr(name, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(name)); value != "" {
		return value
	}
	return fallback
}

func MinTLSVersion(value string) (uint16, error) {
	normalized := strings.ToLower(strings.TrimSpace(value))
	switch normalized {
	case "", "default", "tlsv1.2", "tls1.2", "1.2":
		return tls.VersionTLS12, nil
	case "tlsv1.3", "tls1.3", "1.3":
		return tls.VersionTLS13, nil
	default:
		return 0, fmt.Errorf("unsupported TLS version %q", value)
	}
}

func ParseCertificatePEM(certPEM []byte) (*x509.Certificate, error) {
	rest := certPEM
	for {
		block, remaining := pem.Decode(rest)
		if block == nil {
			return nil, errors.New("no CERTIFICATE block found")
		}
		if block.Type == "CERTIFICATE" {
			cert, err := x509.ParseCertificate(block.Bytes)
			if err != nil {
				return nil, fmt.Errorf("parse certificate: %w", err)
			}
			return cert, nil
		}
		rest = remaining
	}
}

func ParsePrivateKeyPEM(keyPEM []byte) (crypto.Signer, error) {
	rest := keyPEM
	for {
		block, remaining := pem.Decode(rest)
		if block == nil {
			return nil, errors.New("no private key block found")
		}
		switch block.Type {
		case "PRIVATE KEY":
			key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
			if err != nil {
				return nil, fmt.Errorf("parse PKCS8 private key: %w", err)
			}
			signer, ok := key.(crypto.Signer)
			if !ok {
				return nil, errors.New("unsupported private key type")
			}
			return signer, nil
		case "RSA PRIVATE KEY":
			key, err := x509.ParsePKCS1PrivateKey(block.Bytes)
			if err != nil {
				return nil, fmt.Errorf("parse RSA private key: %w", err)
			}
			return key, nil
		case "EC PRIVATE KEY":
			key, err := x509.ParseECPrivateKey(block.Bytes)
			if err != nil {
				return nil, fmt.Errorf("parse EC private key: %w", err)
			}
			return key, nil
		}
		rest = remaining
	}
}

func ValidatePEM(certPEM, keyPEM []byte) (Info, error) {
	cert, err := ParseCertificatePEM(certPEM)
	if err != nil {
		return Info{}, err
	}
	key, err := ParsePrivateKeyPEM(keyPEM)
	if err != nil {
		return Info{}, err
	}
	certPub, err := x509.MarshalPKIXPublicKey(cert.PublicKey)
	if err != nil {
		return Info{}, fmt.Errorf("marshal certificate public key: %w", err)
	}
	keyPub, err := x509.MarshalPKIXPublicKey(key.Public())
	if err != nil {
		return Info{}, fmt.Errorf("marshal private key public part: %w", err)
	}
	if string(certPub) != string(keyPub) {
		return Info{}, errors.New("certificate and private key do not match")
	}
	return certificateInfo(cert), nil
}

func ValidateFiles(certPath, keyPath, caPath string) (Info, error) {
	if strings.TrimSpace(certPath) == "" || strings.TrimSpace(keyPath) == "" {
		return Info{}, errors.New("certificate path and key path are required")
	}
	certPEM, err := os.ReadFile(certPath)
	if err != nil {
		return Info{}, fmt.Errorf("read certificate file: %w", err)
	}
	keyPEM, err := os.ReadFile(keyPath)
	if err != nil {
		return Info{}, fmt.Errorf("read private key file: %w", err)
	}
	info, err := ValidatePEM(certPEM, keyPEM)
	if err != nil {
		return Info{}, err
	}
	if strings.TrimSpace(caPath) != "" {
		caPEM, err := os.ReadFile(caPath)
		if err != nil {
			return Info{}, fmt.Errorf("read CA certificate: %w", err)
		}
		if _, err := ParseCertificatePEM(caPEM); err != nil {
			return Info{}, fmt.Errorf("invalid CA certificate: %w", err)
		}
	}
	return info, nil
}

func certificateInfo(cert *x509.Certificate) Info {
	sans := make([]string, 0, len(cert.DNSNames)+len(cert.IPAddresses))
	sans = append(sans, cert.DNSNames...)
	ips := make([]string, 0, len(cert.IPAddresses))
	for _, ip := range cert.IPAddresses {
		text := ip.String()
		sans = append(sans, text)
		ips = append(ips, text)
	}
	sum := sha256.Sum256(cert.Raw)
	return Info{
		Subject: cert.Subject.String(), Issuer: cert.Issuer.String(),
		SANs: strings.Join(sans, ","), Fingerprint: hex.EncodeToString(sum[:]),
		NotBefore: cert.NotBefore.Unix(), NotAfter: cert.NotAfter.Unix(),
		DNSNames:    append([]string(nil), cert.DNSNames...),
		IPAddresses: ips,
	}
}

func Generate(name, commonName string, sans []string, days int) (Generated, error) {
	if strings.TrimSpace(name) == "" {
		return Generated{}, errors.New("certificate name is required")
	}
	if commonName = strings.TrimSpace(commonName); commonName == "" {
		hostname, _ := os.Hostname()
		if hostname == "" {
			hostname = "jm"
		}
		commonName = hostname
	}
	if days <= 0 {
		days = 1095
	}
	if days > 3650 {
		return Generated{}, errors.New("certificate validity cannot exceed 3650 days")
	}
	hostname, _ := os.Hostname()
	dnsNames := make([]string, 0, len(sans)+3)
	ipAddresses := make([]net.IP, 0, len(sans)+2)
	seen := map[string]bool{}
	for _, raw := range sans {
		for _, value := range strings.FieldsFunc(raw, func(r rune) bool { return r == ',' || r == '\n' || r == ' ' || r == '\t' }) {
			value = strings.TrimSpace(value)
			if value == "" || seen[value] {
				continue
			}
			seen[value] = true
			if ip := net.ParseIP(value); ip != nil {
				ipAddresses = append(ipAddresses, ip)
			} else {
				dnsNames = append(dnsNames, value)
			}
		}
	}
	if !seen[commonName] {
		if ip := net.ParseIP(commonName); ip != nil {
			ipAddresses = append(ipAddresses, ip)
		} else {
			dnsNames = append(dnsNames, commonName)
		}
	}
	if len(dnsNames) == 0 && len(ipAddresses) == 0 {
		if hostname != "" {
			dnsNames = append(dnsNames, hostname)
		}
		dnsNames = append(dnsNames, "jm", "localhost")
		ipAddresses = append(ipAddresses, net.ParseIP("127.0.0.1"))
	}
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return Generated{}, fmt.Errorf("generate RSA key: %w", err)
	}
	serialLimit := new(big.Int).Lsh(big.NewInt(1), 128)
	serial, err := rand.Int(rand.Reader, serialLimit)
	if err != nil {
		return Generated{}, fmt.Errorf("generate certificate serial: %w", err)
	}
	now := time.Now().UTC()
	template := &x509.Certificate{
		SerialNumber: serial,
		Subject: pkix.Name{
			CommonName:   commonName,
			Organization: []string{"DataSafe"},
		},
		NotBefore:             now.Add(-5 * time.Minute),
		NotAfter:              now.Add(time.Duration(days) * 24 * time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		DNSNames:              dnsNames,
		IPAddresses:           ipAddresses,
	}
	parent := template
	signer := crypto.Signer(key)
	var caPEM []byte
	caCertPath := envOr("JM_TLS_CA_CERT", "/etc/jm/tls/ca.crt")
	caKeyPath := envOr("JM_TLS_CA_KEY", "/etc/jm/tls/ca.key")
	if caCertPEM, certErr := os.ReadFile(caCertPath); certErr == nil {
		if caKeyPEM, keyErr := os.ReadFile(caKeyPath); keyErr == nil {
			if caCert, parseErr := ParseCertificatePEM(caCertPEM); parseErr == nil {
				if caKey, parseKeyErr := ParsePrivateKeyPEM(caKeyPEM); parseKeyErr == nil {
					parent = caCert
					signer = caKey
					caPEM = certPEM(caCert.Raw)
				}
			}
		}
	}
	certDER, err := x509.CreateCertificate(rand.Reader, template, parent, &key.PublicKey, signer)
	if err != nil {
		return Generated{}, fmt.Errorf("create certificate: %w", err)
	}
	if len(caPEM) == 0 {
		caPEM = certPEM(certDER)
	}
	keyDER := x509.MarshalPKCS1PrivateKey(key)
	return writeManaged(name, certPEM(certDER), keyPEM(keyDER), caPEM)
}

func SavePEM(name string, certData, keyData, caData []byte) (Generated, error) {
	if strings.TrimSpace(name) == "" {
		return Generated{}, errors.New("certificate name is required")
	}
	if _, err := ValidatePEM(certData, keyData); err != nil {
		return Generated{}, err
	}
	if len(caData) != 0 {
		if _, err := ParseCertificatePEM(caData); err != nil {
			return Generated{}, fmt.Errorf("invalid CA certificate: %w", err)
		}
	}
	return writeManaged(name, certData, keyData, caData)
}

// ValidateCAFile validates a CA-only PEM file used to verify PostgreSQL
// servers or as the root for PostgreSQL client certificates.
func ValidateCAFile(caPath string) (Info, error) {
	if strings.TrimSpace(caPath) == "" {
		return Info{}, errors.New("CA certificate path is required")
	}
	caPEM, err := os.ReadFile(caPath)
	if err != nil {
		return Info{}, fmt.Errorf("read CA certificate: %w", err)
	}
	cert, err := ParseCertificatePEM(caPEM)
	if err != nil {
		return Info{}, fmt.Errorf("invalid CA certificate: %w", err)
	}
	if !cert.IsCA {
		return Info{}, errors.New("certificate is not a CA certificate")
	}
	return certificateInfo(cert), nil
}

// SaveCA stores a CA-only certificate for PostgreSQL server verification.
// The returned CertPath and CAPath point to the same protected PEM file and
// KeyPath is intentionally empty.
func SaveCA(name string, caData []byte) (Generated, error) {
	if strings.TrimSpace(name) == "" {
		return Generated{}, errors.New("certificate name is required")
	}
	cert, err := ParseCertificatePEM(caData)
	if err != nil {
		return Generated{}, fmt.Errorf("invalid CA certificate: %w", err)
	}
	if !cert.IsCA {
		return Generated{}, errors.New("certificate is not a CA certificate")
	}
	dir := ManagedDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return Generated{}, fmt.Errorf("create managed TLS directory: %w", err)
	}
	safe := strings.Trim(managedNamePattern.ReplaceAllString(name, "-"), "-")
	if safe == "" {
		safe = "ca"
	}
	caPath := filepath.Join(dir, fmt.Sprintf("%s-%d-ca.crt", safe, time.Now().UnixNano()))
	if err := writeAtomic(caPath, caData, 0o644); err != nil {
		return Generated{}, err
	}
	return Generated{
		CertPath: caPath, CAPath: caPath, Info: certificateInfo(cert),
	}, nil
}

func writeManaged(name string, certData, keyData, caData []byte) (Generated, error) {
	dir := ManagedDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return Generated{}, fmt.Errorf("create managed TLS directory: %w", err)
	}
	safe := strings.Trim(managedNamePattern.ReplaceAllString(name, "-"), "-")
	if safe == "" {
		safe = "certificate"
	}
	base := fmt.Sprintf("%s-%d", safe, time.Now().UnixNano())
	certPath := filepath.Join(dir, base+".crt")
	keyPath := filepath.Join(dir, base+".key")
	caPath := ""
	if len(caData) != 0 {
		caPath = filepath.Join(dir, base+"-ca.crt")
	}
	if err := writeAtomic(certPath, certData, 0o644); err != nil {
		return Generated{}, err
	}
	if err := writeAtomic(keyPath, keyData, 0o600); err != nil {
		_ = os.Remove(certPath)
		return Generated{}, err
	}
	if caPath != "" {
		if err := writeAtomic(caPath, caData, 0o644); err != nil {
			_ = os.Remove(certPath)
			_ = os.Remove(keyPath)
			return Generated{}, err
		}
	}
	info, err := ValidateFiles(certPath, keyPath, caPath)
	if err != nil {
		_ = RemoveManaged(certPath, keyPath, caPath)
		return Generated{}, err
	}
	return Generated{CertPath: certPath, KeyPath: keyPath, CAPath: caPath, Info: info}, nil
}

func writeAtomic(path string, data []byte, mode os.FileMode) error {
	temp := path + ".tmp"
	if err := os.WriteFile(temp, data, mode); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	if err := os.Chmod(temp, mode); err != nil {
		_ = os.Remove(temp)
		return err
	}
	if err := os.Rename(temp, path); err != nil {
		_ = os.Remove(temp)
		return fmt.Errorf("rename %s: %w", path, err)
	}
	return nil
}

func RemoveManaged(certPath, keyPath, caPath string) error {
	dir := filepath.Clean(ManagedDir())
	for _, path := range []string{certPath, keyPath, caPath} {
		if strings.TrimSpace(path) == "" {
			continue
		}
		cleaned := filepath.Clean(path)
		rel, err := filepath.Rel(dir, cleaned)
		if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
			continue
		}
		if err := os.Remove(cleaned); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

func certPEM(der []byte) []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}

func keyPEM(der []byte) []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: der})
}

func IsExpired(info Info) bool {
	return info.NotAfter > 0 && time.Now().Unix() > info.NotAfter
}

func IsSelfSigned(info Info) bool {
	return info.Subject == info.Issuer
}
