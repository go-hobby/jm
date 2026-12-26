package gorm

import (
	"strings"
	"testing"
)

func TestBuildPrimaryKeyQuery(t *testing.T) {
	tests := []struct {
		name         string
		databaseType string
		schema       string
		table        string
		sqlContains  string
		args         []any
	}{
		{"mysql", "mysql", "app", "users", "INFORMATION_SCHEMA.COLUMNS", []any{"app", "users"}},
		{"mariadb", "mariadb", "app", "users", "INFORMATION_SCHEMA.COLUMNS", []any{"app", "users"}},
		{"postgresql", "postgresql", "public", "users", "pg_index", []any{"public", "users"}},
		{"sqlserver", "sqlserver", "dbo", "users", "sys.indexes", []any{"dbo", "users"}},
		{"oracle", "oracle", "APP", "USERS", "all_constraints", []any{"APP", "USERS"}},
		{"sqlite", "sqlite3", "", "users", "PRAGMA table_info(`users`)", nil},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			query, err := BuildPrimaryKeyQuery(tt.databaseType, tt.schema, tt.table)
			if err != nil {
				t.Fatalf("BuildPrimaryKeyQuery returned an error: %v", err)
			}
			if !strings.Contains(query.SQL, tt.sqlContains) {
				t.Fatalf("query %q does not contain %q", query.SQL, tt.sqlContains)
			}
			if placeholders := strings.Count(query.SQL, "?"); placeholders != len(query.Args) {
				t.Fatalf("placeholder count %d does not match args %v", placeholders, query.Args)
			}
			if len(query.Args) != len(tt.args) {
				t.Fatalf("unexpected args: got %v, want %v", query.Args, tt.args)
			}
			for index := range tt.args {
				if query.Args[index] != tt.args[index] {
					t.Fatalf("unexpected args: got %v, want %v", query.Args, tt.args)
				}
			}
		})
	}
}

func TestBuildPrimaryKeyQueryRejectsUnsupportedDatabase(t *testing.T) {
	if _, err := BuildPrimaryKeyQuery("unknown", "", "users"); err == nil {
		t.Fatal("expected unsupported database type to return an error")
	}
}
