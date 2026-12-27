package api

import (
	"data-safe/app/model"
	"testing"
)

func TestBuildColumnDefaultClause(t *testing.T) {
	defaultValue := func(value string) *string {
		return &value
	}
	tests := []struct {
		name    string
		info    strategyColumnInfo
		mariaDB bool
		want    string
	}{
		{
			name: "keep null default without a clause",
			info: strategyColumnInfo{},
			want: "",
		},
		{
			name:    "keep mariadb quoted literal",
			info:    strategyColumnInfo{ColumnDefault: defaultValue("'NULL'")},
			mariaDB: true,
			want:    " DEFAULT 'NULL'",
		},
		{
			name:    "keep mariadb empty string literal",
			info:    strategyColumnInfo{ColumnDefault: defaultValue("''")},
			mariaDB: true,
			want:    " DEFAULT ''",
		},
		{
			name: "quote mysql literal named NULL",
			info: strategyColumnInfo{ColumnDefault: defaultValue("NULL")},
			want: " DEFAULT 'NULL'",
		},
		{
			name: "quote mysql literal containing an apostrophe",
			info: strategyColumnInfo{ColumnDefault: defaultValue("'quoted'")},
			want: " DEFAULT '''quoted'''",
		},
		{
			name: "keep mysql generated expression",
			info: strategyColumnInfo{ColumnDefault: defaultValue("CURRENT_TIMESTAMP"), Extra: "DEFAULT_GENERATED"},
			want: " DEFAULT CURRENT_TIMESTAMP",
		},
		{
			name: "wrap mysql generated string expression",
			info: strategyColumnInfo{ColumnDefault: defaultValue(`concat(_latin1\'x\',_latin1\'y\')`), Extra: "DEFAULT_GENERATED"},
			want: " DEFAULT (concat(_latin1'x',_latin1'y'))",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := buildColumnDefaultClause(test.info, test.mariaDB); got != test.want {
				t.Fatalf("buildColumnDefaultClause() = %q, want %q", got, test.want)
			}
		})
	}
}

func TestResolveCustomLength(t *testing.T) {
	tests := []struct {
		name       string
		original   int
		requested  int
		want       int
		shouldFail bool
	}{
		{name: "accept larger length", original: 64, requested: 512, want: 512},
		{name: "accept same length", original: 64, requested: 64, want: 64},
		{name: "reject smaller length", original: 64, requested: 32, shouldFail: true},
		{name: "reject over max", original: 64, requested: maxCustomCharacterLength + 1, shouldFail: true},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := resolveCustomLength(test.original, test.requested)
			if test.shouldFail {
				if err == nil {
					t.Fatalf("expected an error for requested length %d", test.requested)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != test.want {
				t.Fatalf("resolveCustomLength() = %d, want %d", got, test.want)
			}
		})
	}
}

func TestShouldShrinkDeletedStrategyColumn(t *testing.T) {
	if shouldShrinkDeletedStrategyColumn(&model.CnfStrategyModel{AlgoType: 2, Type: "varchar(4000)"}, 0) {
		t.Fatal("deleting a masking strategy must never shrink the physical column")
	}
	if !shouldShrinkDeletedStrategyColumn(&model.CnfStrategyModel{AlgoType: 1, Type: "varchar(320)"}, 1) {
		t.Fatal("deleting the last encryption strategy should allow shrinking")
	}
	if shouldShrinkDeletedStrategyColumn(&model.CnfStrategyModel{AlgoType: 1, Type: "varchar(320)"}, 2) {
		t.Fatal("deleting one of multiple encryption strategies must not shrink the column")
	}
}

func TestEstimateEncryptedColumnLength(t *testing.T) {
	tests := []struct {
		name                     string
		algorithm                string
		original, charsetMax     int
		sampleChars, sampleBytes int64
		minimum, recommended     int
	}{
		{"phone sm4 like", "SM4_LIKE", 64, 3, 11, 11, 71, 128},
		{"phone aes", "AES", 64, 3, 11, 11, 27, 64},
		{"chinese name sm4", "SM4", 64, 3, 64, 192, 387, 608},
		{"empty utf8mb4 aes like", "AES_LIKE", 32, 4, 0, 0, 306, 480},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			actual, err := estimateEncryptedColumnLength(test.algorithm, test.original, test.charsetMax, test.sampleChars, test.sampleBytes)
			if err != nil {
				t.Fatal(err)
			}
			if actual.Minimum != test.minimum || actual.Recommended != test.recommended {
				t.Fatalf("estimate = %+v, want minimum=%d recommended=%d", actual, test.minimum, test.recommended)
			}
		})
	}
	if _, err := estimateEncryptedColumnLength("UNKNOWN", 64, 3, 10, 10); err == nil {
		t.Fatal("unknown algorithm was accepted")
	}
}
