package dialect

import (
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// PostgresToken is an exported lexical token used by backend adapters that
// need to rewrite MySQL-compatible statements for PostgreSQL.
type PostgresToken struct {
	Kind  PostgresTokenKind
	Text  string
	Upper string
}

type PostgresTokenKind uint8

const (
	PostgresWhitespace PostgresTokenKind = iota
	PostgresComment
	PostgresWord
	PostgresNumber
	PostgresString
	PostgresDollarString
	PostgresQuotedIdentifier
	PostgresPlaceholder
	PostgresSymbol
)

// TranslatePostgres converts the MySQL orientation emitted by the planner to
// PostgreSQL: backtick identifiers, positional parameters, LIMIT offset/count,
// and the START TRANSACTION spelling. Lexical content inside literals and
// comments is preserved byte for byte.
func TranslatePostgres(sqlText string) (string, error) {
	tokens, err := LexPostgres(sqlText)
	if err != nil {
		return "", err
	}
	informationSchemaQuery := false
	for _, token := range tokens {
		if token.Kind != PostgresQuotedIdentifier || len(token.Text) < 2 {
			continue
		}
		name := strings.ReplaceAll(token.Text[1:len(token.Text)-1], "``", "`")
		name = strings.ReplaceAll(name, `""`, `"`)
		if strings.EqualFold(name, "information_schema") {
			informationSchemaQuery = true
			break
		}
	}
	parameter := 0
	translated := make([]PostgresToken, 0, len(tokens))
	for _, token := range tokens {
		switch token.Kind {
		case PostgresQuotedIdentifier:
			if len(token.Text) >= 2 {
				name := strings.ReplaceAll(token.Text[1:len(token.Text)-1], "``", "`")
				name = strings.ReplaceAll(name, `""`, `"`)
				if informationSchemaQuery {
					name = strings.ToLower(name)
				}
				token.Text = postgresIdentifier(name)
			}
		case PostgresPlaceholder:
			parameter++
			token.Kind = PostgresWord
			token.Text = fmt.Sprintf("$%d", parameter)
			token.Upper = token.Text
		}
		translated = append(translated, token)
	}
	translated = rewritePostgresLimit(translated)
	translated = rewritePostgresTransactionStart(translated)
	var out strings.Builder
	for _, token := range translated {
		out.WriteString(token.Text)
	}
	return out.String(), nil
}

// LexPostgres splits SQL without interpreting bytes inside quoted strings,
// identifiers, comments, or PostgreSQL dollar-quoted literals.
func LexPostgres(sqlText string) ([]PostgresToken, error) {
	var tokens []PostgresToken
	for index := 0; index < len(sqlText); {
		start := index
		ch := sqlText[index]
		switch {
		case isSQLSpace(ch):
			index++
			for index < len(sqlText) && isSQLSpace(sqlText[index]) {
				index++
			}
			tokens = append(tokens, PostgresToken{Kind: PostgresWhitespace, Text: sqlText[start:index]})
		case ch == '-' && index+1 < len(sqlText) && sqlText[index+1] == '-':
			index += 2
			for index < len(sqlText) && sqlText[index] != '\n' {
				index++
			}
			tokens = append(tokens, PostgresToken{Kind: PostgresComment, Text: sqlText[start:index]})
		case ch == '/' && index+1 < len(sqlText) && sqlText[index+1] == '*':
			index += 2
			for index+1 < len(sqlText) && !(sqlText[index] == '*' && sqlText[index+1] == '/') {
				index++
			}
			if index+1 >= len(sqlText) {
				return nil, errors.New("unterminated SQL block comment")
			}
			index += 2
			tokens = append(tokens, PostgresToken{Kind: PostgresComment, Text: sqlText[start:index]})
		case ch == '\'':
			end, err := scanQuotedSQL(sqlText, index, '\'', true)
			if err != nil {
				return nil, err
			}
			index = end
			tokens = append(tokens, PostgresToken{Kind: PostgresString, Text: sqlText[start:index]})
		case ch == '"' || ch == '`':
			end, err := scanQuotedSQL(sqlText, index, ch, false)
			if err != nil {
				return nil, err
			}
			index = end
			tokens = append(tokens, PostgresToken{Kind: PostgresQuotedIdentifier, Text: sqlText[start:index]})
		case ch == '$':
			if end, ok := scanDollarQuoted(sqlText, index); ok {
				index = end
				tokens = append(tokens, PostgresToken{Kind: PostgresDollarString, Text: sqlText[start:index]})
				continue
			}
			index++
			tokens = append(tokens, PostgresToken{Kind: PostgresSymbol, Text: sqlText[start:index]})
		case ch == '?':
			index++
			tokens = append(tokens, PostgresToken{Kind: PostgresPlaceholder, Text: sqlText[start:index]})
		case isSQLIdentifierStart(ch):
			index = scanSQLIdentifier(sqlText, index)
			text := sqlText[start:index]
			tokens = append(tokens, PostgresToken{Kind: PostgresWord, Text: text, Upper: strings.ToUpper(text)})
		case ch >= '0' && ch <= '9':
			index++
			for index < len(sqlText) && (sqlText[index] >= '0' && sqlText[index] <= '9' || sqlText[index] == '.' || sqlText[index] == '_') {
				index++
			}
			tokens = append(tokens, PostgresToken{Kind: PostgresNumber, Text: sqlText[start:index]})
		default:
			_, size := utf8.DecodeRuneInString(sqlText[index:])
			if size <= 0 {
				size = 1
			}
			index += size
			tokens = append(tokens, PostgresToken{Kind: PostgresSymbol, Text: sqlText[start:index]})
		}
	}
	return tokens, nil
}

func scanQuotedSQL(sqlText string, start int, quote byte, backslashEscapes bool) (int, error) {
	for index := start + 1; index < len(sqlText); index++ {
		if backslashEscapes && sqlText[index] == '\\' {
			index++
			if index >= len(sqlText) {
				break
			}
			continue
		}
		if sqlText[index] != quote {
			continue
		}
		if index+1 < len(sqlText) && sqlText[index+1] == quote {
			index++
			continue
		}
		return index + 1, nil
	}
	return 0, errors.New("unterminated SQL literal or identifier")
}

func scanDollarQuoted(sqlText string, start int) (int, bool) {
	index := start + 1
	for index < len(sqlText) && isSQLIdentifierPart(sqlText[index]) && sqlText[index] != '$' {
		index++
	}
	if index >= len(sqlText) || sqlText[index] != '$' {
		return 0, false
	}
	delimiter := sqlText[start : index+1]
	end := strings.Index(sqlText[index+1:], delimiter)
	if end < 0 {
		return 0, false
	}
	return index + 1 + end + len(delimiter), true
}

func scanSQLIdentifier(value string, start int) int {
	index := start
	for index < len(value) {
		ch := value[index]
		if isSQLIdentifierPart(ch) {
			index++
			continue
		}
		if index > start && ch >= 0x80 {
			r, size := utf8.DecodeRuneInString(value[index:])
			if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' {
				index += size
				continue
			}
		}
		break
	}
	return index
}

func isSQLIdentifierStart(ch byte) bool {
	return ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || ch == '_' || ch >= 0x80
}

func isSQLIdentifierPart(ch byte) bool {
	return isSQLIdentifierStart(ch) || ch >= '0' && ch <= '9' || ch == '$'
}

func isSQLSpace(ch byte) bool {
	switch ch {
	case ' ', '\t', '\n', '\r', '\f', '\v':
		return true
	default:
		return false
	}
}

func postgresIdentifier(raw string) string {
	raw = strings.ReplaceAll(raw, "``", "`")
	return `"` + strings.ReplaceAll(raw, `"`, `""`) + `"`
}

func nextSignificant(tokens []PostgresToken, index int) int {
	for index < len(tokens) && (tokens[index].Kind == PostgresWhitespace || tokens[index].Kind == PostgresComment) {
		index++
	}
	return index
}

func postgresLimitAtom(token PostgresToken) bool {
	return token.Kind == PostgresNumber || token.Kind == PostgresPlaceholder || token.Kind == PostgresWord ||
		token.Kind == PostgresString
}

// rewritePostgresLimit handles the common MySQL LIMIT offset, count form.
// More complex expressions are left untouched and rejected by PostgreSQL.
func rewritePostgresLimit(tokens []PostgresToken) []PostgresToken {
	result := make([]PostgresToken, 0, len(tokens))
	for index := 0; index < len(tokens); {
		if tokens[index].Kind != PostgresWord || tokens[index].Upper != "LIMIT" {
			result = append(result, tokens[index])
			index++
			continue
		}
		first := nextSignificant(tokens, index+1)
		if first >= len(tokens) || !postgresLimitAtom(tokens[first]) {
			result = append(result, tokens[index])
			index++
			continue
		}
		comma := nextSignificant(tokens, first+1)
		if comma >= len(tokens) || tokens[comma].Text != "," {
			result = append(result, tokens[index])
			index++
			continue
		}
		second := nextSignificant(tokens, comma+1)
		if second >= len(tokens) || !postgresLimitAtom(tokens[second]) {
			result = append(result, tokens[index])
			index++
			continue
		}
		after := nextSignificant(tokens, second+1)
		if after < len(tokens) {
			next := tokens[after]
			if next.Kind == PostgresSymbol && next.Text != ")" && next.Text != ";" {
				result = append(result, tokens[index])
				index++
				continue
			}
			if next.Kind == PostgresWord && !isPostgresClauseWord(next.Upper) {
				result = append(result, tokens[index])
				index++
				continue
			}
		}
		result = append(result, tokens[index], PostgresToken{Kind: PostgresWhitespace, Text: " "}, tokens[second],
			PostgresToken{Kind: PostgresWhitespace, Text: " "},
			PostgresToken{Kind: PostgresWord, Text: "OFFSET", Upper: "OFFSET"},
			PostgresToken{Kind: PostgresWhitespace, Text: " "},
			tokens[first])
		index = second + 1
	}
	return result
}

func isPostgresClauseWord(upper string) bool {
	switch upper {
	case "FOR", "UNION", "INTERSECT", "EXCEPT", "RETURNING", "OFFSET", "FETCH", "ORDER", "GROUP", "HAVING", "WINDOW":
		return true
	default:
		return false
	}
}

func rewritePostgresTransactionStart(tokens []PostgresToken) []PostgresToken {
	for index := 0; index < len(tokens); index++ {
		if tokens[index].Kind != PostgresWord || tokens[index].Upper != "START" {
			continue
		}
		transaction := nextSignificant(tokens, index+1)
		if transaction >= len(tokens) || tokens[transaction].Kind != PostgresWord || tokens[transaction].Upper != "TRANSACTION" {
			continue
		}
		result := append([]PostgresToken(nil), tokens[:index]...)
		result = append(result, PostgresToken{Kind: PostgresWord, Text: "BEGIN", Upper: "BEGIN"})
		result = append(result, tokens[transaction+1:]...)
		return result
	}
	return tokens
}
