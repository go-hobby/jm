package api

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"data-safe/app/global/consts"
	"data-safe/app/global/variable"
	"data-safe/app/model"
	"data-safe/utils/response"

	"github.com/gin-gonic/gin"
	goMysql "github.com/go-sql-driver/mysql"
	_ "github.com/jackc/pgx/v5/stdlib"
)

const (
	maxExecutableSQLBytes     = 1 << 20
	maxSQLExecRequestBytes    = 8 << 20
	maxSQLExecResultRows      = 200
	maxSQLExecCellBytes       = 64 << 10
	defaultSQLExecTimeout     = 30 * time.Second
	maxSQLExecTimeout         = 5 * time.Minute
	sqlExecTimeoutEnvironment = "JM_DATASAFE_SQL_TIMEOUT_SECONDS"
)

type sqlAction string

const (
	sqlActionQuery sqlAction = "query"
	sqlActionWrite sqlAction = "write"
)

type sqlExecRequest struct {
	DataSourceID int64  `json:"data_source_id"`
	SQL          string `json:"sql"`
	ConfirmWrite bool   `json:"confirm_write"`
}

type sqlExecResult struct {
	Command      string    `json:"command"`
	Action       sqlAction `json:"action"`
	Columns      []string  `json:"columns"`
	Rows         [][]any   `json:"rows"`
	RowCount     int       `json:"row_count"`
	Truncated    bool      `json:"truncated"`
	AffectedRows int64     `json:"affected_rows"`
	LastInsertID int64     `json:"last_insert_id"`
	DurationMS   int64     `json:"duration_ms"`
}

type sqlExecutor interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

type sqlToken struct {
	upper string
}

var errSQLCommentNotAllowed = errors.New("SQL 中不允许包含注释")

// Exec executes one SQL statement through the local jm proxy. The physical
// data source credentials never leave the backend and every request is
// evaluated by the proxy's encryption, masking and audit pipeline.
func (*SQLAudit) Exec(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxSQLExecRequestBytes)
	payload := sqlExecRequest{}
	if err := c.ShouldBindJSON(&payload); err != nil {
		response.Fail(c, consts.ValidatorParamsCheckFailCode, "请求参数格式错误或内容过大", "")
		return
	}
	payload.SQL = strings.TrimSpace(payload.SQL)
	if payload.DataSourceID <= 0 {
		response.Fail(c, consts.ValidatorParamsCheckFailCode, "请选择数据源", "")
		return
	}
	if payload.SQL == "" {
		response.Fail(c, consts.ValidatorParamsCheckFailCode, "请输入要执行的 SQL", "")
		return
	}

	action, command, err := classifySQL(payload.SQL)
	if err != nil {
		response.Fail(c, consts.ValidatorParamsCheckFailCode, err.Error(), "")
		return
	}
	if action == sqlActionWrite && !payload.ConfirmWrite {
		response.Fail(c, consts.ValidatorParamsCheckFailCode, "该 SQL 会修改数据，请二次确认后再执行", "")
		return
	}

	source := model.CnfDataSourceModel{}
	if err := source.FindOne("id = ?", payload.DataSourceID); err != nil {
		response.Fail(c, consts.ServerOccurredErrorCode, "数据源不存在或无法读取", "")
		return
	}
	accountModel := model.CnfShardingSphereModel{}
	proxyAccount, err := accountModel.FindForDataSource(source.ID)
	if err != nil {
		response.Fail(c, consts.ServerOccurredErrorCode, "读取代理应用账号失败："+err.Error(), "")
		return
	}
	if proxyAccount == nil {
		response.Fail(c, consts.ServerOccurredErrorCode, "该数据源没有配置可用的代理应用账号", "")
		return
	}
	if strings.TrimSpace(source.Name) == "" {
		response.Fail(c, consts.ServerOccurredErrorCode, "数据源缺少逻辑库名", "")
		return
	}

	db, err := openProxySQLDB(proxyAccount, &source)
	if err != nil {
		response.Fail(c, consts.ServerOccurredErrorCode, "创建代理连接失败："+err.Error(), "")
		return
	}
	defer db.Close()

	timeout := sqlExecTimeout()
	ctx, cancel := context.WithTimeout(c.Request.Context(), timeout)
	defer cancel()

	result, err := executeSQL(ctx, db, payload.SQL, action, command)
	if err != nil {
		response.Fail(c, consts.ServerOccurredErrorCode, "SQL 执行失败："+err.Error(), "")
		return
	}
	response.Success(c, consts.CurdStatusOkMsg, result)
}

func sqlExecTimeout() time.Duration {
	raw := strings.TrimSpace(os.Getenv(sqlExecTimeoutEnvironment))
	if raw == "" {
		return defaultSQLExecTimeout
	}
	seconds, err := strconv.Atoi(raw)
	if err != nil || seconds <= 0 {
		return defaultSQLExecTimeout
	}
	timeout := time.Duration(seconds) * time.Second
	if timeout > maxSQLExecTimeout {
		return maxSQLExecTimeout
	}
	return timeout
}

func openProxySQLDB(account *model.CnfShardingSphereModel, source *model.CnfDataSourceModel) (*sql.DB, error) {
	if account == nil {
		return nil, errors.New("proxy account is nil")
	}
	if source == nil || strings.TrimSpace(source.Name) == "" {
		return nil, errors.New("logical database is required")
	}
	if isPostgresDataSource(source.Type) {
		target := &url.URL{
			Scheme: "postgres",
			User:   url.UserPassword(account.Username, account.Password),
			Host:   net.JoinHostPort("127.0.0.1", strconv.Itoa(variable.ProxyPort)),
			Path:   "/" + source.Name,
		}
		query := target.Query()
		query.Set("sslmode", "prefer")
		query.Set("connect_timeout", "5")
		query.Set("application_name", "datasafe-sql-exec")
		target.RawQuery = query.Encode()
		db, err := sql.Open("pgx", target.String())
		if err != nil {
			return nil, err
		}
		db.SetMaxOpenConns(1)
		db.SetMaxIdleConns(0)
		return db, nil
	}
	cfg := goMysql.NewConfig()
	cfg.User = account.Username
	cfg.Passwd = account.Password
	cfg.Net = "tcp"
	cfg.Addr = net.JoinHostPort("127.0.0.1", strconv.Itoa(variable.ProxyPort))
	cfg.DBName = source.Name
	cfg.ParseTime = true
	cfg.Loc = time.Local
	cfg.Timeout = 5 * time.Second
	cfg.ReadTimeout = sqlExecTimeout()
	cfg.WriteTimeout = sqlExecTimeout()
	cfg.MultiStatements = false
	cfg.AllowAllFiles = false
	cfg.TLSConfig = "preferred"
	cfg.Params = map[string]string{"charset": "utf8mb4"}
	db, err := sql.Open("mysql", cfg.FormatDSN())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(0)
	return db, nil
}

func executeSQL(ctx context.Context, db sqlExecutor, sqlText string, action sqlAction, command string) (*sqlExecResult, error) {
	started := time.Now()
	result := &sqlExecResult{
		Command: command,
		Action:  action,
		Columns: []string{},
		Rows:    [][]any{},
	}
	if action == sqlActionQuery {
		rows, err := db.QueryContext(ctx, sqlText)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		columns, err := rows.Columns()
		if err != nil {
			return nil, err
		}
		result.Columns = columns
		values := make([]any, len(columns))
		destinations := make([]any, len(columns))
		for i := range values {
			destinations[i] = &values[i]
		}
		for rows.Next() {
			if result.RowCount >= maxSQLExecResultRows {
				result.Truncated = true
				break
			}
			if err := rows.Scan(destinations...); err != nil {
				return nil, err
			}
			row := make([]any, len(values))
			for i, value := range values {
				normalized, truncated := normalizeSQLResultValue(value)
				row[i] = normalized
				result.Truncated = result.Truncated || truncated
			}
			result.Rows = append(result.Rows, row)
			result.RowCount++
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
	} else {
		execResult, err := db.ExecContext(ctx, sqlText)
		if err != nil {
			return nil, err
		}
		if rowsAffected, err := execResult.RowsAffected(); err == nil {
			result.AffectedRows = rowsAffected
		}
		if lastInsertID, err := execResult.LastInsertId(); err == nil {
			result.LastInsertID = lastInsertID
		}
	}
	result.DurationMS = time.Since(started).Milliseconds()
	return result, nil
}

func normalizeSQLResultValue(value any) (any, bool) {
	switch typed := value.(type) {
	case []byte:
		return normalizeSQLBytes(typed)
	case string:
		return normalizeSQLBytes([]byte(typed))
	default:
		return value, false
	}
}

func normalizeSQLBytes(value []byte) (string, bool) {
	if utf8.Valid(value) {
		if len(value) <= maxSQLExecCellBytes {
			return string(value), false
		}
		end := maxSQLExecCellBytes
		for end > 0 && !utf8.Valid(value[:end]) {
			end--
		}
		return string(value[:end]) + "…", true
	}
	encoded := "0x" + hex.EncodeToString(value)
	if len(encoded) <= maxSQLExecCellBytes {
		return encoded, false
	}
	return encoded[:maxSQLExecCellBytes] + "…", true
}

func classifySQL(sqlText string) (sqlAction, string, error) {
	trimmed := strings.TrimSpace(sqlText)
	if trimmed == "" {
		return "", "", errors.New("SQL 不能为空")
	}
	if len(trimmed) > maxExecutableSQLBytes {
		return "", "", fmt.Errorf("SQL 长度不能超过 %d 字节", maxExecutableSQLBytes)
	}
	if strings.IndexByte(trimmed, 0) >= 0 {
		return "", "", errors.New("SQL 不能包含空字符")
	}
	tokens, err := scanSQLTokens(trimmed)
	if err != nil {
		return "", "", err
	}
	if len(tokens) == 0 {
		return "", "", errors.New("SQL 不能为空")
	}
	command := tokens[0].upper
	for index, token := range tokens[1:] {
		if command == "SHOW" && index == 0 && token.upper == "CREATE" {
			continue
		}
		if _, forbidden := forbiddenSQLTokens[token.upper]; forbidden {
			return "", "", fmt.Errorf("不允许执行包含 %s 的语句", token.upper)
		}
	}
	for i := 0; i+1 < len(tokens); i++ {
		if tokens[i].upper == "INTO" && (tokens[i+1].upper == "OUTFILE" || tokens[i+1].upper == "DUMPFILE") {
			return "", "", errors.New("不允许通过 INTO OUTFILE 或 INTO DUMPFILE 写入服务器文件")
		}
		if tokens[i].upper == "FOR" && tokens[i+1].upper == "UPDATE" {
			return "", "", errors.New("执行 SQL 页面不允许使用 FOR UPDATE 锁定数据")
		}
	}
	switch command {
	case "SELECT", "SHOW", "DESCRIBE", "DESC", "EXPLAIN":
		return sqlActionQuery, command, nil
	case "INSERT", "UPDATE", "DELETE":
		return sqlActionWrite, command, nil
	case "WITH":
		return "", "", errors.New("暂不支持 WITH 语句，请改写为单条 SELECT、UPDATE 或 DELETE")
	default:
		return "", "", fmt.Errorf("不支持执行 %s 语句，仅允许 SELECT、SHOW、DESCRIBE、EXPLAIN、INSERT、UPDATE 和 DELETE", command)
	}
}

var forbiddenSQLTokens = map[string]struct{}{
	"ALTER": {}, "CREATE": {}, "DROP": {}, "TRUNCATE": {}, "RENAME": {},
	"GRANT": {}, "REVOKE": {}, "CALL": {}, "LOAD": {}, "LOCK": {}, "UNLOCK": {},
	"HANDLER": {}, "PREPARE": {}, "EXECUTE": {}, "DEALLOCATE": {}, "MERGE": {},
	"KILL": {}, "SHUTDOWN": {}, "FLUSH": {}, "RESET": {}, "PURGE": {},
	"INSTALL": {}, "UNINSTALL": {}, "XA": {}, "LOAD_FILE": {}, "SLEEP": {},
	"BENCHMARK": {},
}

func scanSQLTokens(sqlText string) ([]sqlToken, error) {
	tokens := make([]sqlToken, 0, 32)
	for i := 0; i < len(sqlText); {
		c := sqlText[i]
		if isSQLSpace(c) {
			i++
			continue
		}
		if isSQLWordByte(c) {
			start := i
			i++
			for i < len(sqlText) && isSQLWordByte(sqlText[i]) {
				i++
			}
			tokens = append(tokens, sqlToken{upper: strings.ToUpper(sqlText[start:i])})
			continue
		}
		switch c {
		case '\'', '"':
			next, err := skipSQLQuoted(sqlText, i, c, true)
			if err != nil {
				return nil, err
			}
			i = next
		case '`':
			next, err := skipSQLQuoted(sqlText, i, c, false)
			if err != nil {
				return nil, err
			}
			i = next
		case '#':
			return nil, errSQLCommentNotAllowed
		case '-':
			if i+1 < len(sqlText) && sqlText[i+1] == '-' {
				return nil, errSQLCommentNotAllowed
			}
			i++
		case '/':
			if i+1 < len(sqlText) && sqlText[i+1] == '*' {
				return nil, errSQLCommentNotAllowed
			}
			i++
		case ';':
			next := i + 1
			for next < len(sqlText) && isSQLSpace(sqlText[next]) {
				next++
			}
			if next != len(sqlText) {
				return nil, errors.New("仅允许执行单条 SQL，不能包含多条语句")
			}
			i = len(sqlText)
		default:
			i++
		}
	}
	return tokens, nil
}

func skipSQLQuoted(sqlText string, start int, quote byte, backslashEscapes bool) (int, error) {
	for i := start + 1; i < len(sqlText); i++ {
		if backslashEscapes && sqlText[i] == '\\' {
			i++
			continue
		}
		if sqlText[i] != quote {
			continue
		}
		if i+1 < len(sqlText) && sqlText[i+1] == quote {
			i++
			continue
		}
		return i + 1, nil
	}
	return 0, errors.New("SQL 中存在未闭合的引号")
}

func isSQLSpace(c byte) bool {
	switch c {
	case ' ', '\t', '\n', '\r', '\f', '\v':
		return true
	default:
		return false
	}
}

func isSQLWordByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '$' || c >= utf8.RuneSelf
}
