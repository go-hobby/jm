package api

import "testing"

func TestIsValidDataSourceName(t *testing.T) {
	tests := []struct {
		name string
		want bool
	}{
		{name: "srun4k", want: true},
		{name: "ss_config", want: true},
		{name: "ss-config", want: true},
		{name: "ss_config-2", want: true},
		{name: "_ssconfig", want: false},
		{name: "1ssconfig", want: false},
		{name: "ss.config", want: false},
		{name: "ss config", want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if actual := isValidDataSourceName(tt.name); actual != tt.want {
				t.Fatalf("isValidDataSourceName(%q) = %v, want %v", tt.name, actual, tt.want)
			}
		})
	}
}
