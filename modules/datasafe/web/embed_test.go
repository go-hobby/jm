package web

import (
	"io/fs"
	"strings"
	"testing"
)

func TestEmbeddedSPAIndex(t *testing.T) {
	index, err := fs.ReadFile(Assets, "dist/index.html")
	if err != nil {
		t.Fatalf("read embedded DataSafe index: %v", err)
	}
	if !strings.Contains(strings.ToLower(string(index)), "<html") {
		t.Fatalf("embedded DataSafe index is not HTML")
	}
}
