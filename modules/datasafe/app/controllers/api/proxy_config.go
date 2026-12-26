package api

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"data-safe/app/global/variable"

	"github.com/gin-gonic/gin"
)

const maxProxySnapshotBytes = 16 << 20

// ProxyConfig exposes the generated YAML as a versioned snapshot for Go
// proxies. It uses a service token and deliberately stays outside the user
// JWT group because proxies do not maintain a management login session.
type ProxyConfig struct{}

type proxyConfigFile struct {
	Name    string `json:"name"`
	Content string `json:"content"`
}

type proxyConfigSnapshot struct {
	Version string            `json:"version"`
	Files   []proxyConfigFile `json:"files"`
}

func (*ProxyConfig) Snapshot(c *gin.Context) {
	expected := os.Getenv("DATASAFE_PROXY_TOKEN")
	supplied := c.GetHeader("X-DATASAFE-PROXY-TOKEN")
	if expected == "" || len(supplied) != len(expected) ||
		subtle.ConstantTimeCompare([]byte(supplied), []byte(expected)) != 1 {
		c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"code": 401, "msg": "invalid proxy service token"})
		return
	}
	dir := filepath.Join(variable.EncryptDir, "conf")
	paths := []string{filepath.Join(dir, "global.yaml")}
	files, err := filepath.Glob(filepath.Join(dir, "database-encrypt-*.yaml"))
	if err != nil || len(files) == 0 {
		c.JSON(http.StatusServiceUnavailable, gin.H{"code": 503, "msg": "proxy configuration has not been generated"})
		return
	}
	paths = append(paths, files...)
	sort.Strings(paths)
	snapshot := proxyConfigSnapshot{Files: make([]proxyConfigFile, 0, len(paths))}
	hash := sha256.New()
	total := 0
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"code": 503, "msg": "proxy configuration is incomplete"})
			return
		}
		name := filepath.Base(path)
		total += len(data)
		if total > maxProxySnapshotBytes {
			c.JSON(http.StatusRequestEntityTooLarge, gin.H{"code": 413, "msg": "proxy configuration exceeds size limit"})
			return
		}
		fmt.Fprintf(hash, "%s:%d:", name, len(data))
		hash.Write(data)
		snapshot.Files = append(snapshot.Files, proxyConfigFile{Name: name, Content: string(data)})
	}
	version := hex.EncodeToString(hash.Sum(nil))
	etag := `"` + version + `"`
	c.Header("ETag", etag)
	c.Header("Cache-Control", "no-store")
	c.Header("X-Content-Type-Options", "nosniff")
	if match := strings.TrimSpace(c.GetHeader("If-None-Match")); match == etag {
		c.Status(http.StatusNotModified)
		return
	}
	snapshot.Version = version
	c.JSON(http.StatusOK, snapshot)
}
