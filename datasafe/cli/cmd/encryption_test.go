package cmd

import "testing"

func TestHasCipherMarker(t *testing.T) {
	tests := []struct {
		name  string
		value string
		want  bool
	}{
		{name: "suffix marker", value: "plain|^|", want: true},
		{name: "prefix marker only", value: "|^|plain", want: false},
		{name: "both markers", value: "|^|plain|^|", want: true},
		{name: "plain text", value: "13800138000", want: false},
		{name: "internal marker", value: "prefix|^|suffix", want: true},
		{name: "marker after first character", value: "a|^|suffix", want: true},
		{name: "empty", value: "", want: false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if actual := hasCipherMarker(test.value); actual != test.want {
				t.Fatalf("hasCipherMarker(%q) = %v, want %v", test.value, actual, test.want)
			}
		})
	}
}
