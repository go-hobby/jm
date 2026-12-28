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
		{"XA START 'xid-1'", transactionBegin},
		{"XA BEGIN 'xid-1'", transactionBegin},
		{"XA END 'xid-1'", transactionNone},
		{"XA PREPARE 'xid-1'", transactionNone},
		{"XA COMMIT 'xid-1'", transactionEnd},
		{"XA ROLLBACK 'xid-1'", transactionEnd},
		{"XA RECOVER", transactionNone},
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

func TestDDLLockWaitTimeoutConfiguration(t *testing.T) {
	for value, want := range map[string]int{"": 5, "0": 5, "-1": 5, "12": 12, "61": 60, "invalid": 5} {
		t.Run(value, func(t *testing.T) {
			t.Setenv("JM_DDL_LOCK_WAIT_TIMEOUT_SECONDS", value)
			if got := ddlLockWaitTimeoutSeconds(); got != want {
				t.Fatalf("timeout for %q = %d, want %d", value, got, want)
			}
		})
	}
}

func TestTechnicalAuditStatements(t *testing.T) {
	technical := []struct {
		command string
		sql     string
	}{
		{"COM_STMT_PREPARE", "SELECT 1"},
		{"COM_STMT_CLOSE", ""},
		{"COM_STMT_RESET", ""},
		{"COM_STMT_FETCH", ""},
		{"COM_STMT_SEND_LONG_DATA", ""},
		{"COM_PING", ""},
		{"COM_QUIT", ""},
		{"COM_QUERY", "START TRANSACTION"},
		{"COM_QUERY", "ROLLBACK"},
		{"COM_QUERY", "ROLLBACK TO SAVEPOINT before_update"},
		{"COM_QUERY", "SAVEPOINT before_update"},
		{"COM_QUERY", "RELEASE SAVEPOINT before_update"},
		{"COM_QUERY", "XA START 'xid-1'"},
		{"COM_QUERY", "XA COMMIT 'xid-1'"},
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

func TestClassifyAuditOperation(t *testing.T) {
	tests := []struct {
		command string
		sql     string
		want    string
	}{
		{"COM_QUERY", "INSERT INTO users(name) VALUES ('a')", "INSERT"},
		{"COM_QUERY", "REPLACE INTO users(name) VALUES ('a')", "INSERT"},
		{"COM_STMT_EXECUTE", "UPDATE users SET name=? WHERE id=?", "UPDATE"},
		{"COM_STMT_EXECUTE", "DELETE FROM users WHERE id=?", "DELETE"},
		{"COM_QUERY", "SELECT * FROM users", "QUERY"},
		{"COM_QUERY", "SHOW TABLES", "QUERY"},
		{"COM_QUERY", "EXPLAIN SELECT * FROM users", "QUERY"},
		{"COM_QUERY", "ALTER TABLE users ADD COLUMN x int", "DDL"},
		{"COM_QUERY", "START TRANSACTION", "CONTROL"},
		{"COM_QUERY", "ROLLBACK", "CONTROL"},
		{"COM_QUERY", "SET NAMES utf8mb4", "CONTROL"},
		{"COM_QUERY", "XA START 'xid-1'", "CONTROL"},
		{"COM_QUERY", "/* leading comment */ UPDATE users SET name='x'", "UPDATE"},
		{"COM_QUERY", "", "OTHER"},
		{"COM_STMT_PREPARE", "SELECT * FROM users WHERE id=?", "QUERY"},
	}
	for _, test := range tests {
		if got := classifyAuditOperation(test.command, test.sql); got != test.want {
			t.Errorf("classifyAuditOperation(%q, %q) = %q, want %q", test.command, test.sql, got, test.want)
		}
	}
}
