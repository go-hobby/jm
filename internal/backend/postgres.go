package backend

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/go-hobby/jm/internal/config"
	"github.com/jackc/pgx/v5"
)

// PostgresConn is a session-pinned PostgreSQL connection. The frontend keeps
// using the MySQL protocol while this adapter executes structured PostgreSQL
// queries and materializes MySQL-compatible result packets.
type PostgresConn struct {
	*pgx.Conn
	Schema string
}

func (p *Pool) AcquirePostgres(ctx context.Context) (*PostgresConn, error) {
	if p.src.Type != "postgres" {
		return nil, errors.New("PostgreSQL connection requested from non-PostgreSQL pool")
	}
	s := p.src
	timeout := time.Duration(s.Timeout) * time.Millisecond
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	select {
	case p.slots <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		<-p.slots
		return nil, errors.New("pool closed")
	}
	var reused *PostgresConn
	if n := len(p.pg); n > 0 {
		reused = p.pg[n-1]
		p.pg = p.pg[:n-1]
	}
	p.mu.Unlock()
	if reused != nil {
		if reused.Ping(ctx) == nil {
			return reused, nil
		}
		_ = reused.Close(context.Background())
	}
	cfg, err := postgresConfig(s)
	if err != nil {
		<-p.slots
		return nil, err
	}
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		<-p.slots
		return nil, err
	}
	return &PostgresConn{Conn: conn, Schema: s.Schema}, nil
}

func (p *Pool) ReleasePostgres(c *PostgresConn, reuse bool) {
	defer func() { <-p.slots }()
	if reuse {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		err := c.Reset(ctx)
		cancel()
		if err == nil {
			p.mu.Lock()
			if !p.closed {
				p.pg = append(p.pg, c)
				p.mu.Unlock()
				return
			}
			p.mu.Unlock()
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	_ = c.Close(ctx)
	cancel()
}

// Reset returns a pooled session to a clean, schema-pinned state.
func (c *PostgresConn) Reset(ctx context.Context) error {
	if c == nil || c.Conn == nil {
		return errors.New("PostgreSQL connection is nil")
	}
	if c.PgConn().TxStatus() != 'I' {
		if _, err := c.Exec(ctx, "ROLLBACK"); err != nil {
			return err
		}
	}
	if err := c.DeallocateAll(ctx); err != nil {
		return err
	}
	if _, err := c.Exec(ctx, "RESET ALL"); err != nil {
		return err
	}
	if _, err := c.Exec(ctx, "SET standard_conforming_strings = off"); err != nil {
		return err
	}
	_, err := c.Exec(ctx, "SET search_path TO "+quoteIdentifier(c.Schema))
	return err
}

func (c *PostgresConn) QueryRows(ctx context.Context, sqlText string, args ...any) (pgx.Rows, error) {
	callArgs := make([]any, 0, len(args)+2)
	callArgs = append(callArgs, pgx.QueryExecModeExec, pgx.QueryResultFormats{0})
	callArgs = append(callArgs, args...)
	return c.Conn.Query(ctx, sqlText, callArgs...)
}

func (c *PostgresConn) UseSchema(ctx context.Context, schema string) error {
	_, err := c.Exec(ctx, "SET search_path TO "+quoteIdentifier(schema))
	return err
}

func (c *PostgresConn) QueryPrepared(ctx context.Context, name string, args ...any) (pgx.Rows, error) {
	callArgs := make([]any, 0, len(args)+1)
	callArgs = append(callArgs, pgx.QueryResultFormats{0})
	callArgs = append(callArgs, args...)
	return c.Conn.Query(ctx, name, callArgs...)
}

func postgresConfig(source config.Source) (*pgx.ConnConfig, error) {
	cfg, err := pgx.ParseConfig("")
	if err != nil {
		return nil, err
	}
	host, portText, err := net.SplitHostPort(source.Address)
	if err != nil {
		return nil, fmt.Errorf("invalid PostgreSQL address: %w", err)
	}
	port, err := strconv.ParseUint(portText, 10, 16)
	if err != nil || port == 0 {
		return nil, errors.New("invalid PostgreSQL port")
	}
	cfg.Host = host
	cfg.Port = uint16(port)
	cfg.Fallbacks = nil
	cfg.User = source.Username
	cfg.Password = source.Password
	cfg.Database = source.Database
	cfg.ConnectTimeout = time.Duration(source.Timeout) * time.Millisecond
	cfg.RuntimeParams = map[string]string{
		"application_name":            "jm",
		"search_path":                 quoteIdentifier(source.Schema),
		"standard_conforming_strings": "off",
		"client_encoding":             "UTF8",
		"TimeZone":                    "UTC",
		"bytea_output":                "hex",
	}
	tlsConfig, err := sourceTLSConfigPostgres(source)
	if err != nil {
		return nil, err
	}
	cfg.TLSConfig = tlsConfig
	return cfg, nil
}

func sourceTLSConfigPostgres(source config.Source) (*tls.Config, error) {
	mode := strings.ToLower(strings.TrimSpace(source.SSLMode))
	if mode == "" {
		if source.TLS {
			mode = "require"
		} else {
			mode = "disable"
		}
	}
	certPath := strings.TrimSpace(source.CertPath)
	keyPath := strings.TrimSpace(source.KeyPath)
	if (certPath == "") != (keyPath == "") {
		return nil, errors.New("PostgreSQL client certificate and key must be configured together")
	}
	if mode == "disable" || mode == "allow" {
		if certPath != "" {
			return nil, errors.New("PostgreSQL client certificate requires TLS")
		}
		return nil, nil
	}
	host, _, err := net.SplitHostPort(source.Address)
	if err != nil {
		return nil, err
	}
	cfg := &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}
	if certPath != "" {
		certificate, err := tls.LoadX509KeyPair(certPath, keyPath)
		if err != nil {
			return nil, fmt.Errorf("load PostgreSQL client certificate: %w", err)
		}
		cfg.Certificates = []tls.Certificate{certificate}
	}
	if strings.TrimSpace(source.CAPath) == "" {
		if mode == "require" || mode == "prefer" {
			cfg.InsecureSkipVerify = true // sslmode=require encrypts without hostname verification.
			return cfg, nil
		}
	} else {
		rootPEM, err := os.ReadFile(strings.TrimSpace(source.CAPath))
		if err != nil {
			return nil, fmt.Errorf("read PostgreSQL CA file: %w", err)
		}
		roots := x509.NewCertPool()
		if !roots.AppendCertsFromPEM(rootPEM) {
			return nil, errors.New("append PostgreSQL CA file: invalid PEM")
		}
		cfg.RootCAs = roots
	}
	if mode == "verify-ca" {
		roots := cfg.RootCAs
		if roots == nil {
			roots, err = x509.SystemCertPool()
			if err != nil {
				return nil, err
			}
		}
		cfg.InsecureSkipVerify = true
		cfg.VerifyConnection = func(state tls.ConnectionState) error {
			if len(state.PeerCertificates) == 0 {
				return errors.New("PostgreSQL server sent no certificate")
			}
			intermediates := x509.NewCertPool()
			for _, cert := range state.PeerCertificates[1:] {
				intermediates.AddCert(cert)
			}
			_, err := state.PeerCertificates[0].Verify(x509.VerifyOptions{
				Roots: roots, Intermediates: intermediates, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
			})
			return err
		}
	}
	return cfg, nil
}

func quoteIdentifier(value string) string {
	return `"` + strings.ReplaceAll(value, `"`, `""`) + `"`
}
