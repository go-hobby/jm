package api

import (
	"data-safe/app/model"
	"strings"
	"testing"
)

func TestPostgresStrategyColumnDDL(t *testing.T) {
	source := &model.CnfDataSourceModel{Type: "postgresql", Schema: "tenant a"}
	ddl, err := strategyColumnDDL(strategyColumnInfo{
		TableName: "users", ColumnName: "phone",
	}, source, false, 512)
	if err != nil {
		t.Fatal(err)
	}
	if ddl != `ALTER TABLE "users" ALTER COLUMN "phone" TYPE VARCHAR(512)` {
		t.Fatalf("PostgreSQL strategy DDL = %q", ddl)
	}
	if !isPostgresDataSource(source.Type) || isPostgresDataSource("mysql") {
		t.Fatal("PostgreSQL data source detection failed")
	}
}

func TestDeclaredCharacterColumnLength(t *testing.T) {
	for columnType, want := range map[string]int{
		"character varying(320)": 320,
		"VARCHAR(128)":           128,
		"char(11)":               11,
		"decimal(12,2)":          0,
		"text":                   1,
		"character varying":      1,
	} {
		if got := declaredCharacterColumnLength(columnType); got != want {
			t.Errorf("%s: length = %d, want %d", columnType, got, want)
		}
	}
}

func TestPostgresDSNUsesSchemaAndTLS(t *testing.T) {
	source := &model.CnfDataSourceModel{
		Type: "postgres", Username: "jm_backend", Password: "p@ss",
		Ip: "pg.internal", Port: 5432, Dbname: "orders", Schema: "tenant_a",
		CaPath: "/etc/ssl/pg-ca.pem",
	}
	dsn := dataSourceDSN(source)
	for _, fragment := range []string{"postgres://", "pg.internal:5432/orders", "search_path=tenant_a", "sslmode=verify-full", "sslrootcert=%2Fetc%2Fssl%2Fpg-ca.pem"} {
		if !strings.Contains(dsn, fragment) {
			t.Fatalf("PostgreSQL DSN %q missing %q", dsn, fragment)
		}
	}
}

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

func TestFixedExpandedColumnLength(t *testing.T) {
	tests := []struct {
		name         string
		column       string
		original     int
		like         bool
		dilatation   int8
		customLength int
		want         int
	}{
		{"varchar 64 aes", "nickname", 64, false, 1, 0, 255},
		{"varchar 64 aes like", "nickname", 64, true, 1, 0, 512},
		{"varchar 128 aes", "nickname", 128, false, 1, 0, 512},
		{"varchar 128 aes like", "nickname", 128, true, 1, 0, 512},
		{"varchar 255 aes", "nickname", 255, false, 1, 0, 1024},
		{"varchar 127 aes like", "nickname", 127, true, 1, 0, 1024},
		{"special phone aes", "phone", 64, false, 1, 0, 255},
		{"special phone aes like", "phone", 64, true, 1, 0, 320},
		{"special user_name aes like", "user_name", 64, true, 1, 0, 320},
		{"custom 600", "phone", 64, false, 2, 600, 600},
		{"custom 256", "phone", 64, false, 2, 256, 256},
		{"existing 4000 never shrinks", "phone", 4000, false, 1, 0, 4000},
		{"existing 1024 stays 1024", "nickname", 1024, false, 1, 0, 1024},
		{"no expansion", "nickname", 64, false, 0, 0, 64},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			actual, err := fixedExpandedColumnLength(test.column, test.original, test.like, test.dilatation, test.customLength)
			if err != nil {
				t.Fatal(err)
			}
			if actual != test.want {
				t.Fatalf("fixedExpandedColumnLength() = %d, want %d", actual, test.want)
			}
		})
	}
	if _, err := fixedExpandedColumnLength("phone", 64, false, 2, 32); err == nil {
		t.Fatal("custom length smaller than original was accepted")
	}
	if _, err := fixedExpandedColumnLength("phone", 64, false, 9, 0); err == nil {
		t.Fatal("invalid dilatation mode was accepted")
	}
}

func TestExpansionRequiresConfirmation(t *testing.T) {
	tests := []struct {
		name     string
		original int
		expanded int
		want     bool
	}{
		{"512 does not require confirmation", 64, 512, false},
		{"1024 requires confirmation", 255, 1024, true},
		{"custom 600 requires confirmation", 64, 600, true},
		{"existing 4000 without change", 4000, 4000, false},
		{"shrink is not expansion", 4000, 1024, false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := expansionRequiresConfirmation(test.original, test.expanded); got != test.want {
				t.Fatalf("expansionRequiresConfirmation(%d, %d) = %v, want %v",
					test.original, test.expanded, got, test.want)
			}
		})
	}
	plans := []columnExpansionPlan{
		{Table: "users", Column: "phone", OriginalLength: 64, ExpandedLength: 512, RequiresConfirmation: false},
		{Table: "users", Column: "nickname", OriginalLength: 255, ExpandedLength: 1024, RequiresConfirmation: true},
	}
	if !expansionPlansNeedConfirmation(plans) {
		t.Fatal("plans with an expansion above 512 must require confirmation")
	}
	labels := expansionConfirmationLabels(plans)
	if len(labels) != 1 || labels[0] != "users.nickname(255→1024)" {
		t.Fatalf("confirmation labels = %v", labels)
	}
}
