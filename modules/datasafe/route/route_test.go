package route

import "testing"

func TestPprofDisabledByDefault(t *testing.T) {
	t.Setenv("JM_ENABLE_PPROF", "")
	t.Setenv("DATASAFE_ENABLE_PPROF", "")
	if pprofEnabled() {
		t.Fatal("pprof must stay disabled by default")
	}
}

func TestPprofExplicitOptIn(t *testing.T) {
	t.Setenv("JM_ENABLE_PPROF", "true")
	if !pprofEnabled() {
		t.Fatal("JM_ENABLE_PPROF=true did not enable pprof")
	}
}
