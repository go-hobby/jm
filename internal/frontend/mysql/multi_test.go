package mysql

import "testing"

func TestSplitSQLStatements(t *testing.T) {
	got, err := splitSQLStatements("SELECT 1 AS first_value; SELECT 2 AS second_value")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0] != "SELECT 1 AS first_value" || got[1] != "SELECT 2 AS second_value" {
		t.Fatalf("split = %#v", got)
	}
}
