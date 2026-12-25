package gorm

import (
	"fmt"
	"strings"
)

// QuoteIdentifier quotes a MySQL identifier after rejecting empty or oversized names.
func QuoteIdentifier(identifier string) (string, error) {
	identifier = strings.TrimSpace(identifier)
	if identifier == "" {
		return "", fmt.Errorf("identifier cannot be empty")
	}
	if strings.ContainsRune(identifier, '\x00') {
		return "", fmt.Errorf("identifier contains NUL")
	}
	if len([]rune(identifier)) > 64 {
		return "", fmt.Errorf("identifier exceeds MySQL 64-character limit")
	}
	return "`" + strings.ReplaceAll(identifier, "`", "``") + "`", nil
}

// QuoteMySQLString quotes a string literal for use where placeholders are not supported, such as DDL.
func QuoteMySQLString(value string) string {
	replacer := strings.NewReplacer(
		"\\", "\\\\",
		"'", "''",
		"\x00", "\\0",
		"\n", "\\n",
		"\r", "\\r",
		"\x1a", "\\Z",
	)
	return "'" + replacer.Replace(value) + "'"
}
