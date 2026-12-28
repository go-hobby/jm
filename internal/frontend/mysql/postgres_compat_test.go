package mysql

import (
	"strings"
	"testing"
)

func TestRewritePostgresSystemVariables(t *testing.T) {
	input := `SELECT @@version_comment, @@session.character_set_client, @@transaction_isolation`
	rewritten := rewritePostgresSystemVariables(input, true)
	for _, want := range []string{"'PostgreSQL'", "'utf8mb4'", "current_setting('transaction_isolation')"} {
		if !strings.Contains(rewritten, want) {
			t.Fatalf("rewritten system variables = %q, want %q", rewritten, want)
		}
	}
	if strings.Contains(rewritten, "@@") {
		t.Fatalf("rewritten system variables retained @@: %q", rewritten)
	}
}

func TestPostgresJDBCTypeMapping(t *testing.T) {
	tests := []struct {
		pgType       string
		size, scale  int64
		expectedJDBC int64
		expectedType string
	}{
		{"bigint", 64, 0, -5, "BIGINT"},
		{"integer", 32, 0, 4, "INT"},
		{"smallint", 16, 0, 5, "SMALLINT"},
		{"boolean", 1, 0, -7, "BIT"},
		{"numeric(10,2)", 10, 2, 2, "DECIMAL"},
		{"bytea", 0, 0, -4, "LONGBLOB"},
		{"timestamp without time zone", 0, 0, 93, "TIMESTAMP"},
		{"character varying(32)", 32, 0, 12, "VARCHAR"},
	}
	for _, test := range tests {
		jdbcCode, mysqlName, _ := postgresJDBCType(test.pgType, test.size, test.scale)
		if jdbcCode != test.expectedJDBC || mysqlName != test.expectedType {
			t.Errorf("%s -> (%d, %s), want (%d, %s)",
				test.pgType, jdbcCode, mysqlName, test.expectedJDBC, test.expectedType)
		}
	}
}

func TestIsPostgresJDBCColumnsMetadata(t *testing.T) {
	query := `SELECT TABLE_SCHEMA, NULL, TABLE_NAME, COLUMN_NAME, COLUMN_TYPE AS DATA_TYPE, IF(EXTRA LIKE '%auto_increment%','YES','NO') AS IS_AUTOINCREMENT FROM INFORMATION_SCHEMA.COLUMNS`
	if !isPostgresJDBCColumnsMetadata(query) {
		t.Fatal("Connector/J getColumns metadata query was not detected")
	}
	if isPostgresJDBCColumnsMetadata("SELECT column_name FROM information_schema.columns") {
		t.Fatal("ordinary information_schema query was misclassified")
	}
}
