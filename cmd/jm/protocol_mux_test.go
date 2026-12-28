package main

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"testing"
	"time"

	"github.com/go-hobby/jm/internal/cluster"
	"github.com/go-hobby/jm/internal/config"
	mysqlfrontend "github.com/go-hobby/jm/internal/frontend/mysql"
	postgresfrontend "github.com/go-hobby/jm/internal/frontend/postgres"
	"github.com/jackc/pgx/v5"
)

func TestClassifyPostgresStartupAndRestorePrefix(t *testing.T) {
	server, client := net.Pipe()
	defer server.Close()
	defer client.Close()
	payload := make([]byte, 12)
	binary.BigEndian.PutUint32(payload[0:4], 12)
	binary.BigEndian.PutUint32(payload[4:8], 196608)
	copy(payload[8:], "ok")
	go func() { _, _ = client.Write(payload) }()
	isPostgres, prefix := classifyFrontendProtocol(server)
	if !isPostgres || len(prefix) != 8 {
		t.Fatalf("classification = postgres:%v prefix=%x", isPostgres, prefix)
	}
	restored := &prefixedConn{
		Conn: server, reader: io.MultiReader(bytesReader(prefix), server),
	}
	got := make([]byte, len(payload))
	if _, err := io.ReadFull(restored, got); err != nil {
		t.Fatal(err)
	}
	if string(got) != string(payload) {
		t.Fatalf("restored stream = %x, want %x", got, payload)
	}
}

func bytesReader(data []byte) io.Reader {
	return &sliceReader{data: data}
}

type sliceReader struct {
	data []byte
}

func (r *sliceReader) Read(p []byte) (int, error) {
	if len(r.data) == 0 {
		return 0, io.EOF
	}
	n := copy(p, r.data)
	r.data = r.data[n:]
	return n, nil
}

func TestProtocolMuxDrainsIdlePostgresSession(t *testing.T) {
	snapshot, err := config.Load("../../example")
	if err != nil {
		t.Fatal(err)
	}
	source := snapshot.DB["demo"].Source
	source.Type = "postgres"
	source.Schema = "public"
	snapshot.DB["demo"].Source = source
	runner := cluster.New("")
	runner.Current.Store(&cluster.State{Snapshot: snapshot})
	runner.Ready.Store(true)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	licenseOK := func() error { return nil }
	go func() {
		done <- serveProxyProtocols(ctx, listener,
			mysqlfrontend.Frontend{Runtime: runner, Drain: 100 * time.Millisecond, LicenseCheck: licenseOK},
			postgresfrontend.Frontend{Runtime: runner, Drain: 100 * time.Millisecond, LicenseCheck: licenseOK},
		)
	}()
	cfg, err := pgx.ParseConfig("postgres://demo:demo_local_only@" + listener.Addr().String() + "/demo?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	client, err := pgx.ConnectConfig(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close(context.Background())
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("protocol mux did not drain an idle PostgreSQL session")
	}
}

func TestPostgresFrontendDrainsIdleSession(t *testing.T) {
	snapshot, err := config.Load("../../example")
	if err != nil {
		t.Fatal(err)
	}
	source := snapshot.DB["demo"].Source
	source.Type = "postgres"
	source.Schema = "public"
	snapshot.DB["demo"].Source = source
	runner := cluster.New("")
	runner.Current.Store(&cluster.State{Snapshot: snapshot})
	runner.Ready.Store(true)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- (postgresfrontend.Frontend{
			Runtime: runner, Drain: 100 * time.Millisecond,
			LicenseCheck: func() error { return nil },
		}).Serve(ctx, listener)
	}()
	cfg, err := pgx.ParseConfig("postgres://demo:demo_local_only@" + listener.Addr().String() + "/demo?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	client, err := pgx.ConnectConfig(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close(context.Background())
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("PostgreSQL frontend did not drain an idle session")
	}
}
