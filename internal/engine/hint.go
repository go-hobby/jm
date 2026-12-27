package engine

import (
	"fmt"
	"strings"
)

type SQLHint struct {
	SkipEncrypt bool
	SkipMask    bool
}

// extractSQLHint parses a ShardingSphere-style block hint and removes that
// block comment from the SQL sent to TiDB parser and the backend.
//
// Supported syntax:
//
//	/* SHARDINGSPHERE_HINT: MASK=false, ENCRYPT=true */
//
// The Java alias "/* ShardingSphere hint: ... */" and lowercase keys are also
// accepted. Hints apply only to the current SQL statement.
func extractSQLHint(sqlText string) (string, SQLHint, error) {
	var result SQLHint
	var out strings.Builder
	out.Grow(len(sqlText))
	var quote byte
	lineComment := false
	for index := 0; index < len(sqlText); index++ {
		ch := sqlText[index]
		if lineComment {
			out.WriteByte(ch)
			if ch == '\n' {
				lineComment = false
			}
			continue
		}
		if quote != 0 {
			out.WriteByte(ch)
			if ch == '\\' && index+1 < len(sqlText) {
				index++
				out.WriteByte(sqlText[index])
				continue
			}
			if ch == quote {
				if index+1 < len(sqlText) && sqlText[index+1] == quote {
					index++
					out.WriteByte(sqlText[index])
					continue
				}
				quote = 0
			}
			continue
		}
		switch ch {
		case '\'', '"', '`':
			quote = ch
			out.WriteByte(ch)
		case '#':
			lineComment = true
			out.WriteByte(ch)
		case '-':
			out.WriteByte(ch)
			if index+1 < len(sqlText) && sqlText[index+1] == '-' {
				next := index + 2
				if next == len(sqlText) || sqlText[next] == ' ' || sqlText[next] == '\t' ||
					sqlText[next] == '\r' || sqlText[next] == '\n' {
					lineComment = true
					index++
					out.WriteByte(sqlText[index])
				}
			}
		case '/':
			if index+1 >= len(sqlText) || sqlText[index+1] != '*' {
				out.WriteByte(ch)
				continue
			}
			end := strings.Index(sqlText[index+2:], "*/")
			if end < 0 {
				return "", SQLHint{}, fmt.Errorf("unterminated SQL comment")
			}
			end += index + 2
			comment := sqlText[index : end+2]
			hintBody, recognized := hintCommentBody(comment)
			if !recognized {
				out.WriteString(comment)
				index = end + 1
				continue
			}
			if err := applySQLHint(&result, hintBody); err != nil {
				return "", SQLHint{}, err
			}
			out.WriteByte(' ')
			index = end + 1
		default:
			out.WriteByte(ch)
		}
	}
	return strings.TrimSpace(out.String()), result, nil
}

func hintCommentBody(comment string) (string, bool) {
	if len(comment) < 4 {
		return "", false
	}
	body := strings.TrimSpace(comment[2 : len(comment)-2])
	upper := strings.ToUpper(body)
	for _, prefix := range []string{"SHARDINGSPHERE_HINT:", "SHARDINGSPHERE HINT:"} {
		if strings.HasPrefix(upper, prefix) {
			return strings.TrimSpace(body[len(prefix):]), true
		}
	}
	return "", false
}

func applySQLHint(target *SQLHint, body string) error {
	for _, item := range strings.Split(body, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		key, value, found := strings.Cut(item, "=")
		if !found {
			continue
		}
		key = strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(key), " ", ""))
		value = strings.TrimSpace(value)
		enabled, err := parseHintBool(value)
		if err != nil {
			return fmt.Errorf("invalid SQL HINT %s: %w", key, err)
		}
		switch key {
		case "MASK", "MASK_ENABLED":
			target.SkipMask = !enabled
		case "ENCRYPT", "ENCRYPTION", "ENCRYPT_ENABLED":
			target.SkipEncrypt = !enabled
		case "SKIP_SQL_REWRITE":
			// ShardingSphere Java compatibility: skipping SQL rewrite also
			// keeps encryption/decryption rewrites out of this statement.
			target.SkipEncrypt = enabled
		}
	}
	return nil
}

func parseHintBool(value string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "true", "1", "on", "yes":
		return true, nil
	case "false", "0", "off", "no":
		return false, nil
	default:
		return false, fmt.Errorf("expected true or false")
	}
}
