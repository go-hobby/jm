package controlmigrate

import (
	"encoding/hex"
	"strings"
	"testing"
	"time"

	goMysql "github.com/go-sql-driver/mysql"
)

func TestNormalizeSourceDSNEnablesParseTimeAndUTF8MB4(t *testing.T) {
	dsn, err := normalizeSourceDSN("icc:secret@tcp(127.0.0.1:3506)/ss_config?charset=utf8")
	if err != nil {
		t.Fatalf("normalizeSourceDSN() error = %v", err)
	}
	cfg, err := goMysql.ParseDSN(dsn)
	if err != nil {
		t.Fatalf("ParseDSN() error = %v", err)
	}
	if !cfg.ParseTime {
		t.Fatal("ParseTime = false, want true")
	}
	if cfg.Loc != time.Local {
		t.Fatalf("Loc = %v, want local", cfg.Loc)
	}
	if !strings.Contains(dsn, "charset=utf8mb4") {
		t.Fatalf("DSN %q does not select utf8mb4", dsn)
	}
}

func TestNormalizeSourceDSNRequiresDatabase(t *testing.T) {
	if _, err := normalizeSourceDSN("icc:secret@tcp(127.0.0.1:3506)/"); err == nil {
		t.Fatal("expected error for DSN without database")
	}
}

func TestConvertForTarget(t *testing.T) {
	tests := []struct {
		name   string
		value  any
		column targetColumn
		want   any
	}{
		{name: "nil", value: nil, column: targetColumn{udtName: "int8"}, want: nil},
		{name: "mysql bool to pg bool", value: []byte("1"), column: targetColumn{udtName: "bool"}, want: true},
		{name: "zero bool to pg bool", value: int64(0), column: targetColumn{udtName: "bool"}, want: false},
		{name: "int to smallint", value: int64(2), column: targetColumn{udtName: "int2"}, want: int16(2)},
		{name: "int to integer", value: []byte("42"), column: targetColumn{udtName: "int4"}, want: int32(42)},
		{name: "int to bigint", value: []byte("9000000000"), column: targetColumn{udtName: "int8"}, want: int64(9000000000)},
		{name: "text to string", value: []byte("中文"), column: targetColumn{udtName: "text"}, want: "中文"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := convertForTarget(test.value, test.column)
			if err != nil {
				t.Fatalf("convertForTarget() error = %v", err)
			}
			if got != test.want {
				t.Fatalf("convertForTarget() = %#v, want %#v", got, test.want)
			}
		})
	}
}

func TestConvertForTargetRejectsSmallintOverflow(t *testing.T) {
	_, err := convertForTarget(int64(40000), targetColumn{udtName: "int2"})
	if err == nil || !strings.Contains(err.Error(), "smallint") {
		t.Fatalf("convertForTarget() error = %v, want smallint overflow", err)
	}
}

func TestCanonicalRowMatchesMySQLAndPostgresValueRepresentations(t *testing.T) {
	columns := []targetColumn{
		{name: "id", udtName: "int8"},
		{name: "enabled", udtName: "bool"},
		{name: "name", udtName: "varchar"},
		{name: "created_at", udtName: "timestamptz"},
	}
	location := time.FixedZone("CST", 8*60*60)
	sourceValues := []any{
		[]byte("7"),
		[]byte("1"),
		[]byte("张三"),
		time.Date(2026, 12, 28, 10, 20, 30, 123456000, location),
	}
	targetValues := []any{
		int64(7),
		true,
		"张三",
		time.Date(2026, 12, 28, 2, 20, 30, 123456000, time.UTC),
	}
	sourceDigest, err := canonicalRow(sourceValues, columns)
	if err != nil {
		t.Fatalf("source canonicalRow() error = %v", err)
	}
	targetDigest, err := canonicalRow(targetValues, columns)
	if err != nil {
		t.Fatalf("target canonicalRow() error = %v", err)
	}
	if hex.EncodeToString(sourceDigest) != hex.EncodeToString(targetDigest) {
		t.Fatalf("digests differ: source=%x target=%x", sourceDigest, targetDigest)
	}
}

func TestBuildTruncateSQLQuotesReservedTableNames(t *testing.T) {
	query := buildTruncateSQL("public", []string{"cnf_strategy", "ss_count"})
	if !strings.Contains(query, `"public"."cnf_strategy"`) || !strings.Contains(query, `"public"."ss_count"`) {
		t.Fatalf("unexpected truncate SQL: %s", query)
	}
	if !strings.HasSuffix(query, "RESTART IDENTITY") {
		t.Fatalf("truncate SQL does not restart identities: %s", query)
	}
}
