package common

import (
	"crypto/md5"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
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
	previousCode := CurrentLicenseCode()
	variable.LicenseUrl = server.URL
	SetLicenseCode("test-license")
	InvalidateLicenseOnlineCache()
	t.Cleanup(func() {
		variable.LicenseUrl = previousURL
		SetLicenseCode(previousCode)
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

func testLicenseCode(machineID, date string) string {
	sum := md5.Sum([]byte(fmt.Sprintf("%s:%s:%s:%s", machineID, variable.Project, date, variable.LicenseSalt)))
	signature := hex.EncodeToString(sum[:])
	return signature[:len(signature)-6] + date
}

func TestValidateCurrentLicenseEnforcesSignatureMachineAndExpiry(t *testing.T) {
	previousCode := CurrentLicenseCode()
	t.Cleanup(func() {
		SetLicenseCode(previousCode)
		InvalidateLicenseOnlineCache()
	})

	machineID := "machine-license-test"
	futureDate := time.Now().AddDate(0, 1, 0).Format("060102")
	validCode := testLicenseCode(machineID, futureDate)
	SetLicenseCode(validCode)
	if got := CurrentLicenseCode(); got != validCode {
		t.Fatalf("CurrentLicenseCode() = %q", got)
	}
	if err := ValidateCurrentLicense(machineID); err != nil {
		t.Fatalf("valid license rejected: %v", err)
	}
	if err := ValidateCurrentLicense("another-machine"); err == nil || !strings.Contains(err.Error(), "授权不合法") {
		t.Fatalf("machine mismatch error = %v", err)
	}

	expiredDate := time.Now().AddDate(0, 0, -1).Format("060102")
	SetLicenseCode(testLicenseCode(machineID, expiredDate))
	if err := ValidateCurrentLicense(machineID); err == nil || !strings.Contains(err.Error(), "授权过期") {
		t.Fatalf("expired license error = %v", err)
	}

	tampered := testLicenseCode(machineID, futureDate)
	if tampered[0] == '0' {
		tampered = "1" + tampered[1:]
	} else {
		tampered = "0" + tampered[1:]
	}
	SetLicenseCode(tampered)
	if err := ValidateCurrentLicense(machineID); err == nil || !strings.Contains(err.Error(), "授权不合法") {
		t.Fatalf("tampered license error = %v", err)
	}

	SetLicenseCode("")
	if err := ValidateCurrentLicense(machineID); err == nil || !strings.Contains(err.Error(), "未授权") {
		t.Fatalf("missing license error = %v", err)
	}
}

func TestLicenseCodeUpdatesAreSafeAcrossGoroutines(t *testing.T) {
	previousCode := CurrentLicenseCode()
	t.Cleanup(func() {
		SetLicenseCode(previousCode)
		InvalidateLicenseOnlineCache()
	})

	const machineID = "race-machine"
	date := time.Now().AddDate(0, 1, 0).Format("060102")
	code := testLicenseCode(machineID, date)
	SetLicenseCode(code)

	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 200; i++ {
			SetLicenseCode(code)
		}
	}()
	for i := 0; i < 200; i++ {
		_ = CurrentLicenseCode()
		_ = ValidateCurrentLicense(machineID)
	}
	<-done
}

func BenchmarkValidateCurrentLicenseCached(b *testing.B) {
	previousCode := CurrentLicenseCode()
	b.Cleanup(func() {
		SetLicenseCode(previousCode)
		InvalidateLicenseOnlineCache()
	})

	const machineID = "benchmark-machine"
	date := time.Now().AddDate(0, 1, 0).Format("060102")
	SetLicenseCode(testLicenseCode(machineID, date))
	if err := ValidateCurrentLicense(machineID); err != nil {
		b.Fatal(err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := ValidateCurrentLicense(machineID); err != nil {
			b.Fatal(err)
		}
	}
}
