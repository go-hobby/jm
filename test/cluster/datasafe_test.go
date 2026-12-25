package cluster_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/go-hobby/jm/internal/cluster"
	"github.com/go-hobby/jm/internal/config"
)

func TestDataSafeConfigSource(t *testing.T) {
	backend := os.Getenv("JM_TEST_BACKEND")
	if backend == "" {
		t.Skip("requires disposable MariaDB/MySQL")
	}
	dbData, err := os.ReadFile("../../example/database-encrypt-demo.yaml")
	if err != nil {
		t.Fatal(err)
	}
	globalData, err := os.ReadFile("../../example/global.yaml")
	if err != nil {
		t.Fatal(err)
	}
	dbYAML := strings.ReplaceAll(string(dbData), "127.0.0.1:3306", backend)
	snapshot := config.RemoteSnapshot{
		Version: "v1",
		Files: []config.RemoteFile{
			{Name: "global.yaml", Content: string(globalData)},
			{Name: "database-encrypt-demo.yaml", Content: dbYAML},
		},
	}
	etag := `"v1"`
	var mu sync.Mutex
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-DATASAFE-PROXY-TOKEN") != "integration-secret" {
			http.Error(w, "denied", http.StatusUnauthorized)
			return
		}
		mu.Lock()
		currentETag := etag
		body, _ := json.Marshal(snapshot)
		mu.Unlock()
		if r.Header.Get("If-None-Match") == currentETag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", currentETag)
		_, _ = w.Write(body)
	}))
	defer server.Close()
	t.Setenv("JM_DATASAFE_TOKEN", "integration-secret")
	bootstrap := filepath.Join(t.TempDir(), "global.yaml")
	bootstrapYAML := "cluster:\n  enabled: false\n  nodeId: remote-test\n  configSource: datasafe\n  dataSafeUrl: " + server.URL + "\n"
	if err := os.WriteFile(bootstrap, []byte(bootstrapYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	runner := cluster.New(filepath.Dir(bootstrap))
	ctx := context.Background()
	if err := runner.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	defer runner.Close()
	first := runner.Current.Load()
	if first == nil || first.DB["demo"].Source.Max != 20 || first.Global.Cluster.ConfigSource != "datasafe" {
		t.Fatalf("initial remote snapshot: %+v", first)
	}
	mu.Lock()
	snapshot.Files[1].Content = strings.Replace(dbYAML, "maxPoolSize: 20", "maxPoolSize: 15", 1)
	etag = `"v2"`
	mu.Unlock()
	if err := runner.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	second := runner.Current.Load()
	if second == first || second.DB["demo"].Source.Max != 15 {
		t.Fatal("remote update not activated")
	}
	if err := runner.Reload(ctx); err != nil || runner.Current.Load() != second {
		t.Fatalf("304 changed active snapshot: %v", err)
	}
	mu.Lock()
	snapshot.Files[1].Content = "invalid: ["
	etag = `"v3"`
	mu.Unlock()
	if err := runner.Reload(ctx); err == nil || runner.Current.Load() != second {
		t.Fatal("invalid remote snapshot replaced active config")
	}
}
