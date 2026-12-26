package httpsecurity

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestParseAllowedSources(t *testing.T) {
	allowed, err := ParseAllowedSources("127.0.0.1, 192.168.0.0/24;::1")
	if err != nil {
		t.Fatal(err)
	}
	if len(allowed) != 3 {
		t.Fatalf("prefix count = %d, want 3: %v", len(allowed), allowed)
	}
	if _, err := ParseAllowedSources("192.168.0.0/33"); err == nil {
		t.Fatal("accepted invalid CIDR")
	}
}

func TestRestrictSourceUsesDirectPeerOnly(t *testing.T) {
	allowed, err := ParseAllowedSources("192.168.0.0/24")
	if err != nil {
		t.Fatal(err)
	}
	handler := RestrictSource(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}), allowed)

	request := httptest.NewRequest(http.MethodGet, "http://manager/", nil)
	request.RemoteAddr = "192.168.0.34:50000"
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusNoContent {
		t.Fatalf("allowed source status = %d", response.Code)
	}

	request = httptest.NewRequest(http.MethodGet, "http://manager/", nil)
	request.RemoteAddr = "203.0.113.9:50000"
	request.Header.Set("X-Forwarded-For", "192.168.0.34")
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusForbidden {
		t.Fatalf("spoofed forwarding header status = %d", response.Code)
	}
}
