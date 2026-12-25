package api

import "testing"

func TestCalculateProxyTuningForTypicalHost(t *testing.T) {
	actual := calculateProxyTuning(10, 14, 1)
	if actual.MaxPoolSize != 320 {
		t.Fatalf("MaxPoolSize = %d, want 320", actual.MaxPoolSize)
	}
	if actual.MinPoolSize != 16 {
		t.Fatalf("MinPoolSize = %d, want 16", actual.MinPoolSize)
	}
	if actual.ConnectionTimeoutMilliseconds != 5000 {
		t.Fatalf("ConnectionTimeoutMilliseconds = %d, want 5000", actual.ConnectionTimeoutMilliseconds)
	}
	if actual.FrontendExecutorSize != 20 {
		t.Fatalf("FrontendExecutorSize = %d, want 20", actual.FrontendExecutorSize)
	}
}

func TestCalculateProxyTuningLimitsAndInstances(t *testing.T) {
	if actual := calculateProxyTuning(1, 1, 1); actual.MaxPoolSize != 100 {
		t.Fatalf("small host MaxPoolSize = %d, want 100", actual.MaxPoolSize)
	}
	if actual := calculateProxyTuning(32, 128, 1); actual.MaxPoolSize != 400 {
		t.Fatalf("large host MaxPoolSize = %d, want 400", actual.MaxPoolSize)
	}
	if actual := calculateProxyTuning(10, 14, 2); actual.MaxPoolSize != 160 {
		t.Fatalf("two instances MaxPoolSize = %d, want 160", actual.MaxPoolSize)
	}
	if actual := calculateProxyTuning(1, 1, 16); actual.MaxPoolSize != 50 {
		t.Fatalf("many instances MaxPoolSize = %d, want 50", actual.MaxPoolSize)
	}
}

func TestEnvPositiveIntFallback(t *testing.T) {
	if actual := envPositiveInt("PROXY_TEST_UNSET_ENV", 42); actual != 42 {
		t.Fatalf("fallback = %d, want 42", actual)
	}
	t.Setenv("PROXY_TEST_ENV", "256")
	if actual := envPositiveInt("PROXY_TEST_ENV", 42); actual != 256 {
		t.Fatalf("env value = %d, want 256", actual)
	}
}
