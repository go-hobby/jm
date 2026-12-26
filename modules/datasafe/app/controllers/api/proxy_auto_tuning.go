package api

import (
	"os"
	"runtime"
	"strconv"
	"strings"
)

const (
	poolSizePerCPU           = 32
	poolSizePerMemoryGB      = 24
	poolSizeFloor            = 100
	poolSizeCeiling          = 400
	poolSizePerInstanceFloor = 50
	minPoolDivider           = 20
	minPoolFloor             = 5
	defaultPoolTimeoutMillis = 5000
	frontendThreadsPerCPU    = 2
	frontendThreadsFloor     = 16
)

type proxyTuning struct {
	MaxPoolSize                   int
	MinPoolSize                   int
	ConnectionTimeoutMilliseconds int
	FrontendExecutorSize          int
}

// currentProxyTuning calculates proxy pool and frontend settings for the current host.
// Environment overrides: PROXY_INSTANCE_COUNT, PROXY_POOL_MAX_SIZE, PROXY_POOL_MIN_SIZE,
// PROXY_POOL_TIMEOUT_MS, PROXY_FRONTEND_EXECUTOR_SIZE.
func currentProxyTuning() proxyTuning {
	tuning := calculateProxyTuning(runtime.NumCPU(), detectTotalMemoryGB(), envPositiveInt("PROXY_INSTANCE_COUNT", 1))
	tuning.MaxPoolSize = envPositiveInt("PROXY_POOL_MAX_SIZE", tuning.MaxPoolSize)
	tuning.MinPoolSize = envPositiveInt("PROXY_POOL_MIN_SIZE", tuning.MinPoolSize)
	if tuning.MinPoolSize > tuning.MaxPoolSize {
		tuning.MinPoolSize = tuning.MaxPoolSize
	}
	tuning.ConnectionTimeoutMilliseconds = envPositiveInt("PROXY_POOL_TIMEOUT_MS", tuning.ConnectionTimeoutMilliseconds)
	tuning.FrontendExecutorSize = envPositiveInt("PROXY_FRONTEND_EXECUTOR_SIZE", tuning.FrontendExecutorSize)
	return tuning
}

func calculateProxyTuning(cpu int, totalMemoryGB int, instances int) proxyTuning {
	if cpu < 1 {
		cpu = 1
	}
	if instances < 1 {
		instances = 1
	}
	maxPoolSize := cpu * poolSizePerCPU
	if totalMemoryGB > 0 {
		memoryCap := totalMemoryGB * poolSizePerMemoryGB
		if maxPoolSize > memoryCap {
			maxPoolSize = memoryCap
		}
	}
	if maxPoolSize < poolSizeFloor {
		maxPoolSize = poolSizeFloor
	}
	if maxPoolSize > poolSizeCeiling {
		maxPoolSize = poolSizeCeiling
	}
	maxPoolSize /= instances
	if maxPoolSize < poolSizePerInstanceFloor {
		maxPoolSize = poolSizePerInstanceFloor
	}
	minPoolSize := maxPoolSize / minPoolDivider
	if minPoolSize < minPoolFloor {
		minPoolSize = minPoolFloor
	}
	frontendThreads := cpu * frontendThreadsPerCPU
	if frontendThreads < frontendThreadsFloor {
		frontendThreads = frontendThreadsFloor
	}
	return proxyTuning{
		MaxPoolSize:                   maxPoolSize,
		MinPoolSize:                   minPoolSize,
		ConnectionTimeoutMilliseconds: defaultPoolTimeoutMillis,
		FrontendExecutorSize:          frontendThreads,
	}
}

func detectTotalMemoryGB() int {
	data, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(data), "\n") {
		if !strings.HasPrefix(line, "MemTotal:") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			return 0
		}
		kb, err := strconv.Atoi(fields[1])
		if err != nil || kb <= 0 {
			return 0
		}
		const kbPerGB = 1024 * 1024
		return (kb + kbPerGB - 1) / kbPerGB
	}
	return 0
}

func envPositiveInt(key string, fallback int) int {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value <= 0 {
		return fallback
	}
	return value
}
