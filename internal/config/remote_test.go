package config

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestFetchAndDecodeSnapshot(t *testing.T) {
	local, err := Load("../../example")
	if err != nil {
		t.Fatal(err)
	}
	names := []string{"global.yaml", "database-encrypt-demo.yaml"}
	snapshot := RemoteSnapshot{Version: "remote-v1"}
	for _, name := range names {
		data, err := os.ReadFile(filepath.Join("../../example", name))
		if err != nil {
			t.Fatal(err)
		}
		snapshot.Files = append(snapshot.Files, RemoteFile{Name: name, Content: string(data)})
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/admin/proxy/config" || r.Header.Get("X-DATASAFE-PROXY-TOKEN") != "service-secret" {
			http.Error(w, "denied", http.StatusUnauthorized)
			return
		}
		if r.Header.Get("If-None-Match") == `"v1"` {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", `"v1"`)
		_ = json.NewEncoder(w).Encode(snapshot)
	}))
	defer server.Close()
	files, etag, unchanged, err := FetchSnapshot(context.Background(), server.URL, "service-secret", "")
	if err != nil || unchanged || etag != `"v1"` {
		t.Fatalf("fetch: %v %q %v", err, etag, unchanged)
	}
	remote, err := DecodeFiles(files, &Cluster{
		NodeID:       local.Global.Cluster.NodeID,
		Enabled:      false,
		ConfigSource: "datasafe",
		DataSafeURL:  server.URL,
	})
	if err != nil || remote.DB["demo"] == nil || remote.Global.Cluster.DataSafeURL != server.URL {
		t.Fatalf("decode: %+v, %v", remote, err)
	}
	if remote.Version != local.Version {
		// DataSafeURL is part of the local cluster overlay and must not alter
		// the shared business configuration fingerprint.
		t.Fatal("transport settings changed the published configuration version")
	}
	_, _, unchanged, err = FetchSnapshot(context.Background(), server.URL, "service-secret", etag)
	if err != nil || !unchanged {
		t.Fatalf("cache check: %v %v", err, unchanged)
	}
	if _, _, _, err := FetchSnapshot(context.Background(), server.URL, "wrong", ""); err == nil {
		t.Fatal("unauthorized snapshot accepted")
	}
}
