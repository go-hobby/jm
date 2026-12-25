package mysql

import "testing"

func TestClassifyTransactionControl(t *testing.T) {
	tests := []struct {
		sql  string
		want transactionBoundary
	}{
		{"START TRANSACTION", transactionBegin},
		{"/* request */ begin work", transactionBegin},
		{"COMMIT", transactionEnd},
		{"ROLLBACK", transactionEnd},
		{"ROLLBACK WORK", transactionEnd},
		{"ROLLBACK TO SAVEPOINT before_update", transactionNone},
		{"ROLLBACK WORK TO SAVEPOINT before_update", transactionNone},
		{"SAVEPOINT before_update", transactionNone},
		{"SELECT 1", transactionNone},
	}
	for _, test := range tests {
		if got := classifyTransactionControl(test.sql); got != test.want {
			t.Errorf("classifyTransactionControl(%q) = %v, want %v", test.sql, got, test.want)
		}
	}
}

func TestAuditTransactionIDsAreUnique(t *testing.T) {
	first := nextAuditTransactionID()
	second := nextAuditTransactionID()
	if first == "" || second == "" || first == second {
		t.Fatalf("transaction IDs are not unique: %q %q", first, second)
	}
}

func TestTechnicalAuditStatements(t *testing.T) {
	technical := []struct {
		command string
		sql     string
	}{
		{"COM_STMT_PREPARE", "SELECT 1"},
		{"COM_QUERY", "START TRANSACTION"},
		{"COM_QUERY", "ROLLBACK"},
		{"COM_QUERY", "ROLLBACK TO SAVEPOINT before_update"},
		{"COM_QUERY", "SAVEPOINT before_update"},
		{"COM_QUERY", "RELEASE SAVEPOINT before_update"},
	}
	for _, item := range technical {
		if !isTechnicalAuditStatement(item.command, item.sql) {
			t.Errorf("%s %q should be technical", item.command, item.sql)
		}
	}
	for _, item := range []struct {
		command string
		sql     string
	}{
		{"COM_QUERY", "SELECT 1"},
		{"COM_QUERY", "UPDATE users SET status=1 WHERE id=1"},
		{"COM_STMT_EXECUTE", "SELECT 1"},
	} {
		if isTechnicalAuditStatement(item.command, item.sql) {
			t.Errorf("%s %q should be business SQL", item.command, item.sql)
		}
	}
}
