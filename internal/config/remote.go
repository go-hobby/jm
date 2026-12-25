package config

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"
)

const maxSnapshotBytes = 16 << 20

type RemoteSnapshot struct {
	Version string       `json:"version"`
	Files   []RemoteFile `json:"files"`
}

type RemoteFile struct {
	Name    string `json:"name"`
	Content string `json:"content"`
}

// FetchSnapshot downloads a complete configuration from DataSafe. Redirects
// are rejected so the service token is never forwarded to another origin.
func FetchSnapshot(ctx context.Context, baseURL, token, etag string) (map[string][]byte, string, bool, error) {
	endpoint := strings.TrimRight(strings.TrimSpace(baseURL), "/") + "/admin/proxy/config"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, "", false, err
	}
	req.Header.Set("Accept", "application/json")
	if token != "" {
		req.Header.Set("X-DATASAFE-PROXY-TOKEN", token)
	}
	if etag != "" {
		req.Header.Set("If-None-Match", etag)
	}
	client := &http.Client{
		Timeout: 5 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return errors.New("DataSafe redirect denied")
		},
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, "", false, fmt.Errorf("DataSafe config request failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotModified {
		return nil, etag, true, nil
	}
	if resp.StatusCode != http.StatusOK {
		return nil, "", false, fmt.Errorf("DataSafe config returned HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxSnapshotBytes+1))
	if err != nil || len(body) > maxSnapshotBytes {
		return nil, "", false, errors.New("DataSafe config response exceeds size limit")
	}
	var snapshot RemoteSnapshot
	if err := json.Unmarshal(body, &snapshot); err != nil {
		return nil, "", false, errors.New("invalid DataSafe config response")
	}
	files := make(map[string][]byte, len(snapshot.Files))
	for _, file := range snapshot.Files {
		if file.Name == "" || strings.ContainsAny(file.Name, `/\`) || file.Name == "." || file.Name == ".." {
			return nil, "", false, errors.New("invalid file name in DataSafe snapshot")
		}
		if _, exists := files[file.Name]; exists {
			return nil, "", false, fmt.Errorf("duplicate file %q in DataSafe snapshot", file.Name)
		}
		files[file.Name] = []byte(file.Content)
	}
	if len(files) == 0 {
		return nil, "", false, errors.New("DataSafe snapshot contains no files")
	}
	version := strings.TrimSpace(resp.Header.Get("ETag"))
	if version == "" {
		version = contentETag(files)
	}
	return files, version, false, nil
}

func contentETag(files map[string][]byte) string {
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)
	hash := sha256.New()
	for _, name := range names {
		fmt.Fprintf(hash, "%s:%d:", name, len(files[name]))
		hash.Write(files[name])
	}
	return `"` + hex.EncodeToString(hash.Sum(nil)) + `"`
}
