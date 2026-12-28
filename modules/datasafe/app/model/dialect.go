package model

import (
	"strings"

	"gorm.io/gorm"
)

func quoteDBIdentifier(db *gorm.DB, identifier string) string {
	if db != nil && strings.EqualFold(db.Dialector.Name(), "postgres") {
		return `"` + strings.ReplaceAll(identifier, `"`, `""`) + `"`
	}
	return "`" + strings.ReplaceAll(identifier, "`", "``") + "`"
}

func quoteDBIdentifierList(db *gorm.DB, identifiers ...string) string {
	quoted := make([]string, len(identifiers))
	for index, identifier := range identifiers {
		quoted[index] = quoteDBIdentifier(db, identifier)
	}
	return strings.Join(quoted, ",")
}

func normalizeSelectColumns(selection string) []string {
	if strings.TrimSpace(selection) == "*" || selection == "" {
		return []string{selection}
	}
	parts := strings.Split(selection, ",")
	columns := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		part = strings.Trim(part, "`\"")
		if part != "" {
			columns = append(columns, part)
		}
	}
	return columns
}
