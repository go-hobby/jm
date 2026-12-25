package api

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"data-safe/app/global/variable"

	"github.com/gin-gonic/gin"
)

func TestProxyConfigSnapshot(t *testing.T) {
	dir := t.TempDir()
	conf := filepath.Join(dir, "conf")
	if err := os.Mkdir(conf, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(conf, "global.yaml"), []byte("authority: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(conf, "database-encrypt-demo.yaml")
	if err := os.WriteFile(dbPath, []byte("databaseName: demo\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	oldDir := variable.EncryptDir
	variable.EncryptDir = dir
	t.Cleanup(func() { variable.EncryptDir = oldDir })
	t.Setenv("DATASAFE_PROXY_TOKEN", "test-service-token")
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.GET("/admin/proxy/config", new(ProxyConfig).Snapshot)

	request := func(etag string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/admin/proxy/config", nil)
		req.Header.Set("X-DATASAFE-PROXY-TOKEN", "test-service-token")
		if etag != "" {
			req.Header.Set("If-None-Match", etag)
		}
		response := httptest.NewRecorder()
		router.ServeHTTP(response, req)
		return response
	}
	unauthorized := httptest.NewRequest(http.MethodGet, "/admin/proxy/config", nil)
	denied := httptest.NewRecorder()
	router.ServeHTTP(denied, unauthorized)
	if denied.Code != http.StatusUnauthorized {
		t.Fatalf("missing token: %d", denied.Code)
	}
	first := request("")
	if first.Code != http.StatusOK || first.Header().Get("ETag") == "" || first.Body.Len() == 0 {
		t.Fatalf("snapshot: %d %s", first.Code, first.Body.String())
	}
	etag := first.Header().Get("ETag")
	cached := request(etag)
	if cached.Code != http.StatusNotModified || cached.Body.Len() != 0 {
		t.Fatalf("cached snapshot: %d %s", cached.Code, cached.Body.String())
	}
	if err := os.WriteFile(dbPath, []byte("databaseName: changed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	changed := request(etag)
	if changed.Code != http.StatusOK || changed.Header().Get("ETag") == etag {
		t.Fatalf("changed snapshot: %d %s", changed.Code, changed.Body.String())
	}
	if err := os.Remove(dbPath); err != nil {
		t.Fatal(err)
	}
	missing := request("")
	if missing.Code != http.StatusServiceUnavailable {
		t.Fatalf("missing database file: %d", missing.Code)
	}
}
