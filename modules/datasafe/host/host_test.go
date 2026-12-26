package host

import "testing"

func TestPackageVersion(t *testing.T) {
	if Version() != "v2.0.0" {
		t.Fatalf("package version = %q, want v2.0.0", Version())
	}
}
