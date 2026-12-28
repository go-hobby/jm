package mysql

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

type transactionBoundary uint8

const (
	transactionNone transactionBoundary = iota
	transactionBegin
	transactionEnd
)

var auditTransactionSequence atomic.Uint64

func ddlLockWaitTimeoutSeconds() int {
	raw := strings.TrimSpace(os.Getenv("JM_DDL_LOCK_WAIT_TIMEOUT_SECONDS"))
	seconds, err := strconv.Atoi(raw)
	if err != nil || seconds <= 0 {
		return 5
	}
	if seconds > 60 {
		return 60
	}
	return seconds
}

func nextAuditTransactionID() string {
	sequence := auditTransactionSequence.Add(1)
	return fmt.Sprintf("tx-%x-%x", time.Now().UnixMicro(), sequence)
}

// classifyTransactionControl only recognizes statements that explicitly open
// or close a transaction batch. SAVEPOINT and ROLLBACK TO remain inside the
// current batch.
func classifyTransactionControl(sqlText string) transactionBoundary {
	words := leadingSQLWords(sqlText, 4)
	if len(words) == 0 {
		return transactionNone
	}
	switch words[0] {
	case "XA":
		if len(words) > 1 {
			switch words[1] {
			case "START", "BEGIN":
				return transactionBegin
			case "COMMIT", "ROLLBACK":
				return transactionEnd
			}
		}
		return transactionNone
	case "BEGIN":
		return transactionBegin
	case "START":
		if len(words) > 1 && words[1] == "TRANSACTION" {
			return transactionBegin
		}
	case "COMMIT":
		return transactionEnd
	case "ROLLBACK":
		for index := 1; index < len(words) && index <= 2; index++ {
			if words[index] == "TO" {
				return transactionNone
			}
		}
		return transactionEnd
	}
	return transactionNone
}

// isTechnicalAuditStatement marks protocol bookkeeping and transaction
// control records. They are omitted from storage by default and can be
// enabled explicitly for full protocol diagnostics.
func isTechnicalAuditStatement(command, sqlText string) bool {
	switch command {
	case "COM_STMT_PREPARE", "COM_STMT_CLOSE", "COM_STMT_RESET", "COM_STMT_FETCH",
		"COM_STMT_SEND_LONG_DATA", "COM_PING", "COM_QUIT":
		return true
	}
	if command != "COM_QUERY" {
		return false
	}
	words := leadingSQLWords(sqlText, 3)
	if len(words) == 0 {
		return false
	}
	switch words[0] {
	case "START", "BEGIN", "COMMIT", "ROLLBACK", "SAVEPOINT":
		return true
	case "XA":
		return true
	case "RELEASE":
		return len(words) > 1 && words[1] == "SAVEPOINT"
	default:
		return false
	}
}

func classifyAuditOperation(command, sqlText string) string {
	if command != "COM_QUERY" && command != "COM_STMT_PREPARE" && command != "COM_STMT_EXECUTE" {
		return "OTHER"
	}
	words := leadingSQLWords(sqlText, 1)
	if len(words) == 0 {
		return "OTHER"
	}
	switch words[0] {
	case "SELECT", "SHOW", "DESCRIBE", "DESC", "EXPLAIN":
		return "QUERY"
	case "INSERT", "REPLACE":
		return "INSERT"
	case "UPDATE":
		return "UPDATE"
	case "DELETE":
		return "DELETE"
	case "CREATE", "ALTER", "DROP", "TRUNCATE", "RENAME":
		return "DDL"
	case "START", "BEGIN", "COMMIT", "ROLLBACK", "SAVEPOINT", "RELEASE", "SET", "USE", "GRANT", "REVOKE", "CALL", "LOCK", "UNLOCK", "XA":
		return "CONTROL"
	default:
		return "OTHER"
	}
}

func leadingSQLWords(sqlText string, limit int) []string {
	result := make([]string, 0, limit)
	for i := 0; i < len(sqlText) && len(result) < limit; {
		c := sqlText[i]
		if isSQLSpaceByte(c) {
			i++
			continue
		}
		if c == '/' && i+1 < len(sqlText) && sqlText[i+1] == '*' {
			end := i + 2
			for end+1 < len(sqlText) && !(sqlText[end] == '*' && sqlText[end+1] == '/') {
				end++
			}
			if end+1 < len(sqlText) {
				i = end + 2
			} else {
				i = len(sqlText)
			}
			continue
		}
		if c == '#' || c == '-' && i+1 < len(sqlText) && sqlText[i+1] == '-' {
			for i < len(sqlText) && sqlText[i] != '\n' {
				i++
			}
			continue
		}
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' {
			start := i
			i++
			for i < len(sqlText) && (sqlText[i] >= 'a' && sqlText[i] <= 'z' || sqlText[i] >= 'A' && sqlText[i] <= 'Z' || sqlText[i] == '_') {
				i++
			}
			word := upperASCII(sqlText[start:i])
			result = append(result, word)
			continue
		}
		i++
	}
	return result
}

func isSQLSpaceByte(c byte) bool {
	switch c {
	case ' ', '\t', '\n', '\r', '\f', '\v':
		return true
	default:
		return false
	}
}

func upperASCII(value string) string {
	raw := []byte(value)
	for i, c := range raw {
		if c >= 'a' && c <= 'z' {
			raw[i] = c - ('a' - 'A')
		}
	}
	return string(raw)
}
