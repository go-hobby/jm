package route

import (
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"data-safe/web"
	"github.com/gin-gonic/gin"
)

func TestEmbeddedIndexIsNeverCachedButHashedAssetsAreImmutable(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(ServerStatic("dist", web.Assets))

	index := httptest.NewRecorder()
	router.ServeHTTP(index, httptest.NewRequest(http.MethodGet, "/", nil))
	if index.Code != http.StatusOK {
		t.Fatalf("index status = %d", index.Code)
	}
	if cache := index.Header().Get("Cache-Control"); !strings.Contains(cache, "no-store") {
		t.Fatalf("index Cache-Control = %q", cache)
	}

	entries, err := fs.ReadDir(web.Assets, "dist/assets")
	if err != nil {
		t.Fatal(err)
	}
	assetName := ""
	for _, entry := range entries {
		if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".js") {
			assetName = entry.Name()
			break
		}
	}
	if assetName == "" {
		t.Fatal("embedded SPA has no JavaScript asset")
	}
	asset := httptest.NewRecorder()
	router.ServeHTTP(asset, httptest.NewRequest(http.MethodGet, "/assets/"+assetName, nil))
	if asset.Code != http.StatusOK {
		t.Fatalf("asset status = %d", asset.Code)
	}
	if cache := asset.Header().Get("Cache-Control"); !strings.Contains(cache, "immutable") {
		t.Fatalf("asset Cache-Control = %q", cache)
	}
}
