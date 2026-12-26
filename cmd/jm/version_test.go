package main

import "testing"

func TestDataSafeVersionIsAvailableToUnifiedBinary(t *testing.T) {
	if got := packageVersion(); got != "v2.0.0" {
		t.Fatalf("packageVersion() = %q, want v2.0.0", got)
	}
}
