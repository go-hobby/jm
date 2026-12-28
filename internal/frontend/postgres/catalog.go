package postgres

import (
	"sort"
	"strings"

	"github.com/go-hobby/jm/internal/config"
	"github.com/go-hobby/jm/internal/dialect"
	"github.com/jackc/pgx/v5/pgconn"
)

const pgDatabaseRelationOID = 1262

func isDatabaseCatalogQuery(sqlText string) bool {
	tokens, err := dialect.LexPostgres(sqlText)
	if err != nil {
		return false
	}
	words := significantPostgresTokens(tokens)
	if len(words) == 0 || words[0].Upper != "SELECT" {
		return false
	}
	hasDatabaseCatalog := false
	hasDatname := false
	for _, token := range words {
		switch strings.ToLower(postgresIdentifierName(token.Text)) {
		case "pg_database":
			hasDatabaseCatalog = true
		case "datname":
			hasDatname = true
		}
	}
	return hasDatabaseCatalog && hasDatname
}

func postgresSQLReferencesTable(sqlText string, tables map[string]*config.Table) bool {
	if len(tables) == 0 {
		return false
	}
	tokens, err := dialect.LexPostgres(sqlText)
	if err != nil {
		return false
	}
	for _, token := range tokens {
		if token.Kind != dialect.PostgresWord && token.Kind != dialect.PostgresQuotedIdentifier {
			continue
		}
		identifier := strings.ToLower(postgresIdentifierName(token.Text))
		for table := range tables {
			if identifier == strings.ToLower(table) {
				return true
			}
		}
	}
	return false
}

func (s *session) logicalDatabaseMapping() map[string][]string {
	mapping := map[string][]string{}
	for name, db := range s.state.DB {
		if db == nil || db.Source.Type != "postgres" || !s.grants["*"] && !s.grants[name] {
			continue
		}
		physical := strings.TrimSpace(db.Source.Database)
		if physical == "" {
			continue
		}
		mapping[physical] = append(mapping[physical], name)
	}
	for physical := range mapping {
		sort.Strings(mapping[physical])
	}
	return mapping
}

// rewriteCurrentDatabase changes current_database() to the logical database
// exposed by the proxy. Queries against pg_database are left unchanged so the
// backend can execute their filters and projections; executePlan maps the
// returned physical datname values back to logical names.
func (s *session) rewriteCurrentDatabase(sqlText string) string {
	if s.db == nil || isDatabaseCatalogQuery(sqlText) {
		return sqlText
	}
	tokens, err := dialect.LexPostgres(sqlText)
	if err != nil {
		return sqlText
	}
	literal := quotePostgresLiteral(s.db.Name)
	var out strings.Builder
	for index := 0; index < len(tokens); {
		if end, ok := currentDatabaseCallEnd(tokens, index); ok {
			out.WriteString(literal)
			index = end
			continue
		}
		out.WriteString(tokens[index].Text)
		index++
	}
	return out.String()
}

func currentDatabaseCallEnd(tokens []dialect.PostgresToken, index int) (int, bool) {
	if tokens[index].Kind != dialect.PostgresWord || tokens[index].Upper != "CURRENT_DATABASE" {
		if tokens[index].Kind != dialect.PostgresWord || tokens[index].Upper != "PG_CATALOG" {
			return 0, false
		}
		dot := nextSignificantPostgresToken(tokens, index+1)
		if dot < 0 || tokens[dot].Text != "." {
			return 0, false
		}
		function := nextSignificantPostgresToken(tokens, dot+1)
		if function < 0 || tokens[function].Kind != dialect.PostgresWord ||
			tokens[function].Upper != "CURRENT_DATABASE" {
			return 0, false
		}
		index = function
	}
	open := nextSignificantPostgresToken(tokens, index+1)
	if open < 0 || tokens[open].Text != "(" {
		return 0, false
	}
	close := nextSignificantPostgresToken(tokens, open+1)
	if close < 0 || tokens[close].Text != ")" {
		return 0, false
	}
	return close + 1, true
}

func significantPostgresTokens(tokens []dialect.PostgresToken) []dialect.PostgresToken {
	significant := make([]dialect.PostgresToken, 0, len(tokens))
	for _, token := range tokens {
		if token.Kind == dialect.PostgresWhitespace || token.Kind == dialect.PostgresComment {
			continue
		}
		significant = append(significant, token)
	}
	return significant
}

func nextSignificantPostgresToken(tokens []dialect.PostgresToken, index int) int {
	for ; index < len(tokens); index++ {
		if tokens[index].Kind != dialect.PostgresWhitespace && tokens[index].Kind != dialect.PostgresComment {
			return index
		}
	}
	return -1
}

func quotePostgresLiteral(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "''") + "'"
}

func postgresIdentifierName(value string) string {
	if len(value) >= 2 && value[0] == '"' && value[len(value)-1] == '"' {
		return strings.ReplaceAll(value[1:len(value)-1], `""`, `"`)
	}
	return value
}

func databaseNameColumnIndex(descriptions []pgconn.FieldDescription) int {
	for index, description := range descriptions {
		if description.TableOID == pgDatabaseRelationOID && description.TableAttributeNumber == 1 {
			return index
		}
		if strings.EqualFold(string(description.Name), "datname") {
			return index
		}
	}
	return -1
}

func databaseNameProjectionIndex(sqlText string) int {
	tokens, err := dialect.LexPostgres(sqlText)
	if err != nil {
		return -1
	}
	words := significantPostgresTokens(tokens)
	if len(words) == 0 || words[0].Upper != "SELECT" {
		return -1
	}
	depth := 0
	projection := 0
	for index := 1; index < len(words); index++ {
		token := words[index]
		switch token.Text {
		case "(":
			depth++
			continue
		case ")":
			if depth > 0 {
				depth--
			}
			continue
		}
		if depth == 0 && token.Kind == dialect.PostgresWord && token.Upper == "FROM" {
			break
		}
		if depth == 0 && token.Text == "," {
			projection++
			continue
		}
		if depth == 0 && (token.Kind == dialect.PostgresWord || token.Kind == dialect.PostgresQuotedIdentifier) &&
			strings.EqualFold(postgresIdentifierName(token.Text), "datname") {
			return projection
		}
	}
	return -1
}
