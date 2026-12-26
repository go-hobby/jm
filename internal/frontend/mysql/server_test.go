package mysql

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/go-hobby/jm/internal/cluster"
	"github.com/go-hobby/jm/internal/config"
	"github.com/go-hobby/jm/internal/crypto"
	"github.com/go-hobby/jm/internal/engine"
	driver "github.com/go-sql-driver/mysql"
)

func TestBackfillAutoIncrementAuditPrimary(t *testing.T) {
	codec, err := crypto.New("AES", map[string]string{
		"aes-key-value":         "0123456789abcdef",
		"digest-algorithm-name": "SHA-1",
		"key-id":                "1",
	})
	if err != nil {
		t.Fatal(err)
	}
	column := &config.Column{Name: "name", Physical: "name", Codec: codec}
	plan := &engine.Plan{
		Insert:   true,
		TableDef: &config.Table{Primary: []string{"id"}},
	}
	session := &session{
		db: &config.Database{AutoIncrement: 2},
		auditPairs: []engine.ValuePair{
			{Column: column, Row: 0},
			{Column: column, Row: 1},
			{Column: column, Row: 0, PrimaryKey: `["99"]`},
		},
	}
	session.fillInsertAuditPrimary(plan, 42)
	if session.auditPairs[0].PrimaryKey != `["42"]` ||
		session.auditPairs[1].PrimaryKey != `["44"]` ||
		session.auditPairs[2].PrimaryKey != `["99"]` {
		t.Fatalf("auto-increment audit primary keys: %+v", session.auditPairs)
	}
	session.auditPairs[0].PrimaryKey = ""
	plan.Insert = false
	session.fillInsertAuditPrimary(plan, 42)
	if session.auditPairs[0].PrimaryKey != "" {
		t.Fatalf("non-insert primary was backfilled: %+v", session.auditPairs)
	}
}

func TestTLSAndDrain(t *testing.T) {
	fixture := httptest.NewTLSServer(http.NotFoundHandler())
	defer fixture.Close()
	trust := x509.NewCertPool()
	trust.AddCert(fixture.Certificate())
	if err := driver.RegisterTLSConfig("jmfixture", &tls.Config{RootCAs: trust, MinVersion: tls.VersionTLS12}); err != nil {
		t.Fatal(err)
	}
	defer driver.DeregisterTLSConfig("jmfixture")
	s, e := config.Load("../../../example")
	if e != nil {
		t.Fatal(e)
	}
	r := cluster.New("")
	r.Current.Store(&cluster.State{Snapshot: s})
	r.Ready.Store(true)
	ln, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- (Frontend{Runtime: r, TLS: &tls.Config{Certificates: fixture.TLS.Certificates, MinVersion: tls.VersionTLS12}, Drain: 20 * time.Millisecond}).Serve(ctx, ln)
	}()
	for _, option := range []string{"false", "jmfixture"} {
		db, err := sql.Open("mysql", "demo:demo_local_only@tcp("+ln.Addr().String()+")/demo?readTimeout=2s&tls="+option)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		err = db.Ping()
		if (err == nil) != (option == "jmfixture") {
			t.Fatalf("%s: %v", option, err)
		}
	}
	cancel()
	select {
	case err := <-done:
		if err != nil || r.Active.Load() != 0 {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("drain timeout")
	}
}

func TestTLSOptionalPlaintextDuringRollout(t *testing.T) {
	fixture := httptest.NewTLSServer(http.NotFoundHandler())
	defer fixture.Close()
	trust := x509.NewCertPool()
	trust.AddCert(fixture.Certificate())
	if err := driver.RegisterTLSConfig("jmoptionalfixture", &tls.Config{RootCAs: trust, MinVersion: tls.VersionTLS12}); err != nil {
		t.Fatal(err)
	}
	defer driver.DeregisterTLSConfig("jmoptionalfixture")
	snapshot, err := config.Load("../../../example")
	if err != nil {
		t.Fatal(err)
	}
	runtime := cluster.New("")
	runtime.Current.Store(&cluster.State{Snapshot: snapshot})
	runtime.Ready.Store(true)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- (Frontend{
			Runtime: runtime, AllowPlaintext: true, Drain: 20 * time.Millisecond,
			TLS: &tls.Config{Certificates: fixture.TLS.Certificates, MinVersion: tls.VersionTLS12},
		}).Serve(ctx, listener)
	}()
	for _, option := range []string{"false", "jmoptionalfixture"} {
		db, err := sql.Open("mysql", "demo:demo_local_only@tcp("+listener.Addr().String()+")/demo?readTimeout=2s&tls="+option)
		if err != nil {
			t.Fatal(err)
		}
		if err := db.Ping(); err != nil {
			_ = db.Close()
			t.Fatalf("optional TLS mode rejected tls=%s: %v", option, err)
		}
		_ = db.Close()
	}
	cancel()
	select {
	case err := <-done:
		if err != nil || runtime.Active.Load() != 0 {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("drain timeout")
	}
}
