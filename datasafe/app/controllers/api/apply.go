package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	dscommon "data-safe/app/common"
	"data-safe/app/global/consts"
	"data-safe/app/global/variable"
	safegorm "data-safe/utils/gorm"

	"github.com/gin-gonic/gin"
	goMysql "github.com/go-sql-driver/mysql"
)

func applyCurrentConfig(c *gin.Context) error {
	recorder := httptest.NewRecorder()
	internalContext, _ := gin.CreateTestContext(recorder)
	internalContext.Request = httptest.NewRequest(http.MethodGet, "/admin/apply", nil)
	internalContext.Request.Header.Set("Authorization", c.GetHeader("Authorization"))

	(&Restart{}).Apply(internalContext)

	var result struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &result); err != nil {
		return fmt.Errorf("解析在线发布结果失败: %w", err)
	}
	if recorder.Code != http.StatusOK || result.Code != consts.CurdStatusOkCode {
		if result.Msg == "" {
			result.Msg = "代理在线发布失败"
		}
		return fmt.Errorf("%s", result.Msg)
	}
	return nil
}

func applyProxyRules(targets []proxyApplyTarget) error {
	// The unified jm process reads ss_config directly into memory. Strategies
	// have already been persisted before this callback, so Java DistSQL is not
	// applicable and must not turn a successful save into a UI error.
	if os.Getenv("JM_NATIVE_CONFIG_SOURCE") == "1" {
		return dscommon.RestartProxy()
	}
	for _, target := range targets {
		if err := applyDatabaseRules(target); err != nil {
			return fmt.Errorf("数据库%s在线发布失败: %w", target.DatabaseName, err)
		}
	}
	return nil
}

func applyDatabaseRules(target proxyApplyTarget) error {
	cfg := goMysql.NewConfig()
	cfg.User = "root"
	cfg.Passwd = "root"
	cfg.Net = "tcp"
	cfg.Addr = net.JoinHostPort("127.0.0.1", strconv.Itoa(variable.ProxyPort))
	cfg.DBName = target.DatabaseName
	cfg.Timeout = 10 * time.Second
	cfg.ReadTimeout = 30 * time.Second
	cfg.WriteTimeout = 30 * time.Second

	db, err := sql.Open("mysql", cfg.FormatDSN())
	if err != nil {
		return err
	}
	defer db.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		return fmt.Errorf("连接代理失败: %w", err)
	}
	if err := applyStorageUnit(ctx, db, target.DataSource); err != nil {
		return err
	}
	encryptStatements, err := buildEncryptRuleStatements(target)
	if err != nil {
		return err
	}
	maskStatements, err := buildMaskRuleStatements(target)
	if err != nil {
		return err
	}
	if err := applyRuleType(
		ctx,
		db,
		"SHOW ENCRYPT RULES",
		"ENCRYPT",
		encryptStatements,
	); err != nil {
		return err
	}
	if err := applyRuleType(
		ctx,
		db,
		"SHOW MASK RULES",
		"MASK",
		maskStatements,
	); err != nil {
		return err
	}
	return nil
}

func applyStorageUnit(ctx context.Context, db *sql.DB, ds Ds) error {
	statement := fmt.Sprintf(
		"ALTER STORAGE UNIT ds_0 (URL=%s, USER=%s, PASSWORD=%s, PROPERTIES("+
			"'minPoolSize'=%s, 'connectionTimeoutMilliseconds'=%s, "+
			"'maxLifetimeMilliseconds'=%s, 'idleTimeoutMilliseconds'=%s, 'maxPoolSize'=%s))",
		safegorm.QuoteMySQLString(ds.Url),
		safegorm.QuoteMySQLString(ds.Username),
		safegorm.QuoteMySQLString(ds.Password),
		safegorm.QuoteMySQLString(strconv.Itoa(ds.MinPoolSize)),
		safegorm.QuoteMySQLString(strconv.Itoa(ds.ConnectionTimeoutMilliseconds)),
		safegorm.QuoteMySQLString(strconv.Itoa(ds.MaxLifetimeMilliseconds)),
		safegorm.QuoteMySQLString(strconv.Itoa(ds.IdleTimeoutMilliseconds)),
		safegorm.QuoteMySQLString(strconv.Itoa(ds.MaxPoolSize)),
	)
	if _, err := db.ExecContext(ctx, statement); err != nil {
		return fmt.Errorf("更新存储单元失败: %w", err)
	}
	return nil
}

func applyRuleType(
	ctx context.Context,
	db *sql.DB,
	showSQL, ruleType string,
	desired map[string]string,
) error {
	current, err := showRuleTables(ctx, db, showSQL)
	if err != nil {
		return fmt.Errorf("查询%s规则失败: %w", ruleType, err)
	}
	tables := sortedKeys(desired)
	for _, table := range tables {
		action := "CREATE"
		if current[table] {
			action = "ALTER"
		}
		statement := strings.Replace(desired[table], "{ACTION}", action, 1)
		if _, err := db.ExecContext(ctx, statement); err != nil {
			return fmt.Errorf("%s规则%s失败: %w", ruleType, table, err)
		}
		delete(current, table)
	}
	staleTables := sortedKeys(current)
	for _, table := range staleTables {
		tableName, err := safegorm.QuoteIdentifier(table)
		if err != nil {
			return err
		}
		if _, err := db.ExecContext(ctx, fmt.Sprintf("DROP %s RULE %s", ruleType, tableName)); err != nil {
			return fmt.Errorf("删除%s规则%s失败: %w", ruleType, table, err)
		}
	}
	return nil
}

func showRuleTables(ctx context.Context, db *sql.DB, query string) (map[string]bool, error) {
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	columns, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	tableIndex := 0
	for index, column := range columns {
		if strings.EqualFold(column, "table") {
			tableIndex = index
			break
		}
	}
	result := make(map[string]bool)
	for rows.Next() {
		values := make([]sql.NullString, len(columns))
		destinations := make([]any, len(columns))
		for index := range values {
			destinations[index] = &values[index]
		}
		if err := rows.Scan(destinations...); err != nil {
			return nil, err
		}
		if values[tableIndex].Valid && values[tableIndex].String != "" {
			result[values[tableIndex].String] = true
		}
	}
	return result, rows.Err()
}

func buildEncryptRuleStatements(target proxyApplyTarget) (map[string]string, error) {
	result := make(map[string]string, len(target.EncryptTables))
	for table, rawTable := range target.EncryptTables {
		statement, err := encryptRuleStatement(table, rawTable, target.Encryptors)
		if err != nil {
			return nil, err
		}
		result[table] = statement
	}
	return result, nil
}

func encryptRuleStatement(table string, rawTable any, rawAlgorithms map[string]any) (string, error) {
	tableName, err := safegorm.QuoteIdentifier(table)
	if err != nil {
		return "", err
	}
	tableDefinition, ok := rawTable.(map[string]any)
	if !ok {
		return "", fmt.Errorf("表%s配置格式错误", table)
	}
	columns, ok := tableDefinition["columns"].(map[string]map[string]any)
	if !ok || len(columns) == 0 {
		return "", fmt.Errorf("表%s没有可发布的加密字段", table)
	}
	columnNames := make([]string, 0, len(columns))
	for column := range columns {
		columnNames = append(columnNames, column)
	}
	sort.Strings(columnNames)
	definitions := make([]string, 0, len(columnNames))
	for _, column := range columnNames {
		definition, err := encryptColumnDefinition(table, column, columns[column], rawAlgorithms)
		if err != nil {
			return "", err
		}
		definitions = append(definitions, definition)
	}
	return fmt.Sprintf(
		"{ACTION} ENCRYPT RULE %s (COLUMNS(%s))",
		tableName,
		strings.Join(definitions, ", "),
	), nil
}

func encryptColumnDefinition(table, column string, definition map[string]any, rawAlgorithms map[string]any) (string, error) {
	columnName, err := safegorm.QuoteIdentifier(column)
	if err != nil {
		return "", err
	}
	cipher, ok := definition["cipher"].(map[string]string)
	if !ok {
		return "", fmt.Errorf("表%s字段%s缺少密文字段配置", table, column)
	}
	cipherName, err := safegorm.QuoteIdentifier(cipher["name"])
	if err != nil {
		return "", err
	}
	cipherAlgorithm, err := algorithmSQL(cipher["encryptorName"], rawAlgorithms[cipher["encryptorName"]])
	if err != nil {
		return "", fmt.Errorf("表%s字段%s加密算法无效: %w", table, column, err)
	}
	parts := []string{
		"NAME=" + columnName,
		"CIPHER=" + cipherName,
	}
	likeQuery, hasLikeQuery := definition["likeQuery"].(map[string]string)
	if hasLikeQuery {
		likeColumn, err := safegorm.QuoteIdentifier(likeQuery["name"])
		if err != nil {
			return "", err
		}
		parts = append(parts, "LIKE_QUERY_COLUMN="+likeColumn)
	}
	parts = append(parts, "ENCRYPT_ALGORITHM("+cipherAlgorithm+")")
	if hasLikeQuery {
		likeAlgorithm, err := algorithmSQL(likeQuery["encryptorName"], rawAlgorithms[likeQuery["encryptorName"]])
		if err != nil {
			return "", fmt.Errorf("表%s字段%s模糊查询算法无效: %w", table, column, err)
		}
		parts = append(parts, "LIKE_QUERY_ALGORITHM("+likeAlgorithm+")")
	}
	return "(" + strings.Join(parts, ", ") + ")", nil
}

func buildMaskRuleStatements(target proxyApplyTarget) (map[string]string, error) {
	result := make(map[string]string, len(target.MaskTables))
	for table, rawTable := range target.MaskTables {
		statement, err := maskRuleStatement(table, rawTable, target.MaskAlgorithms)
		if err != nil {
			return nil, err
		}
		result[table] = statement
	}
	return result, nil
}

func maskRuleStatement(table string, rawTable any, rawAlgorithms map[string]any) (string, error) {
	tableName, err := safegorm.QuoteIdentifier(table)
	if err != nil {
		return "", err
	}
	tableDefinition, ok := rawTable.(map[string]any)
	if !ok {
		return "", fmt.Errorf("表%s配置格式错误", table)
	}
	columns, ok := tableDefinition["columns"].(map[string]map[string]any)
	if !ok || len(columns) == 0 {
		return "", fmt.Errorf("表%s没有可发布的脱敏字段", table)
	}
	columnNames := make([]string, 0, len(columns))
	for column := range columns {
		columnNames = append(columnNames, column)
	}
	sort.Strings(columnNames)
	definitions := make([]string, 0, len(columnNames))
	for _, column := range columnNames {
		columnName, err := safegorm.QuoteIdentifier(column)
		if err != nil {
			return "", err
		}
		algorithmName, _ := columns[column]["maskAlgorithm"].(string)
		algorithm, err := algorithmSQL(algorithmName, rawAlgorithms[algorithmName])
		if err != nil {
			return "", fmt.Errorf("表%s字段%s脱敏算法无效: %w", table, column, err)
		}
		definitions = append(definitions, fmt.Sprintf("(NAME=%s, %s)", columnName, algorithm))
	}
	return fmt.Sprintf(
		"{ACTION} MASK RULE %s (COLUMNS(%s))",
		tableName,
		strings.Join(definitions, ", "),
	), nil
}

func algorithmSQL(name string, rawAlgorithm any) (string, error) {
	algorithm, ok := rawAlgorithm.(map[string]any)
	if !ok {
		return "", fmt.Errorf("找不到算法%s", name)
	}
	algorithmType, _ := algorithm["type"].(string)
	if algorithmType == "" {
		return "", fmt.Errorf("算法%s缺少type", name)
	}
	properties := make([]string, 0)
	if rawProperties, ok := algorithm["props"].(map[string]any); ok {
		keys := make([]string, 0, len(rawProperties))
		for key := range rawProperties {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			properties = append(properties, fmt.Sprintf(
				"%s=%s",
				safegorm.QuoteMySQLString(key),
				distSQLPropertyValue(rawProperties[key]),
			))
		}
	}
	return fmt.Sprintf(
		"TYPE(NAME=%s, PROPERTIES(%s))",
		safegorm.QuoteMySQLString(algorithmType),
		strings.Join(properties, ", "),
	), nil
}

func distSQLPropertyValue(value any) string {
	switch typed := value.(type) {
	case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64:
		return fmt.Sprint(typed)
	case float32, float64, bool:
		return fmt.Sprint(typed)
	default:
		return safegorm.QuoteMySQLString(fmt.Sprint(value))
	}
}

func sortedKeys[V any](values map[string]V) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}
