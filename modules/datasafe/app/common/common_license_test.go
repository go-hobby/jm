package common

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"data-safe/app/global/variable"
)

func TestLicenseOnlineUsesFiveMinuteCache(t *testing.T) {
	if LicenseOnlineValidationInterval != 5*time.Minute {
		t.Fatalf("validation interval = %s, want 5m", LicenseOnlineValidationInterval)
	}
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"status":-1,"msg":"未授权"}`)
	}))
	defer server.Close()

	previousURL := variable.LicenseUrl
	previousCode := variable.LicenseCode
	variable.LicenseUrl = server.URL
	variable.LicenseCode = "test-license"
	InvalidateLicenseOnlineCache()
	t.Cleanup(func() {
		variable.LicenseUrl = previousURL
		variable.LicenseCode = previousCode
		InvalidateLicenseOnlineCache()
	})

	if _, err := LicenseOnline(5 * time.Minute); err != nil {
		t.Fatalf("first LicenseOnline: %v", err)
	}
	if _, err := LicenseOnline(5 * time.Minute); err != nil {
		t.Fatalf("cached LicenseOnline: %v", err)
	}
	if requests.Load() != 1 {
		t.Fatalf("online requests = %d, want 1 within 5-minute cache", requests.Load())
	}

	if _, err := LicenseOnline(0); err != nil {
		t.Fatalf("forced LicenseOnline: %v", err)
	}
	if requests.Load() != 2 {
		t.Fatalf("online requests = %d, want 2 after forced refresh", requests.Load())
	}
}
