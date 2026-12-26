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

func TestConfigurePprofProfilesHandlesInvalidValues(t *testing.T) {
	t.Setenv("JM_PPROF_MUTEX_FRACTION", "invalid")
	t.Setenv("JM_PPROF_BLOCK_RATE", "-1")
	configurePprofProfiles()
}
