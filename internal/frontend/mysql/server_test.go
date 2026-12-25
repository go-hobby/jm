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
	driver "github.com/go-sql-driver/mysql"
)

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
