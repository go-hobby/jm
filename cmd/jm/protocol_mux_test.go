package main

import (
	"encoding/binary"
	"io"
	"net"
	"testing"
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
