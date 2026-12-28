package api

import (
	"data-safe/app/global/consts"
	"data-safe/app/model"
	"data-safe/utils/gorm"
	"data-safe/utils/response"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	gormdb "gorm.io/gorm"
)

type Strategy struct {
}

func (*Strategy) List(c *gin.Context) {
	Params := struct {
		Page         int    `form:"page"`
		Size         int    `form:"size"`
		DataSourceId int    `form:"data_source_id"`
		Search       string `form:"search"`
		Status       int    `form:"status"`
		AlgoType     int    `form:"algo_type"`
	}{}
	c.BindQuery(&Params)
	if Params.Page == 0 {
		Params.Page = 1
	}
	if Params.Size == 0 {
		Params.Size = 10
	}
	cnfStrategy := model.CnfStrategyModel{}
	data, count := cnfStrategy.GetList(Params.Page, Params.Size, Params.DataSourceId, Params.Status, Params.Search, Params.AlgoType)
	response.Success(c, consts.CurdStatusOkMsg, map[string]any{
		"list":  data,
		"count": count,
	})
	return
}

var columnsMapping = map[string]struct{}{
	"user_name":      {},
	"user_real_name": {},
	"cert_num":       {},
	"phone":          {},
	"email":          {},
}

const maxCustomCharacterLength = 16383

var declaredLengthPattern = regexp.MustCompile(`\((\d+)(?:,\s*\d+)?\)`)

func declaredCharacterColumnLength(columnType string) int {
	normalized := strings.ToLower(strings.TrimSpace(columnType))
	if !strings.Contains(normalized, "char") && !strings.Contains(normalized, "text") {
		return 0
	}
	if match := declaredLengthPattern.FindStringSubmatch(normalized); len(match) == 2 {
		if length, err := strconv.Atoi(match[1]); err == nil && length > 0 {
			return length
		}
	}
	// text/blob-like character columns have no declared length. Keep a
	// non-zero marker so clients know the column supports string policies.
	return 1
}

type strategyColumnInfo struct {
	TableName     string  `gorm:"column:TABLE_NAME"`
	ColumnName    string  `gorm:"column:COLUMN_NAME"`
	ColumnType    string  `gorm:"column:COLUMN_TYPE"`
	IsNullable    string  `gorm:"column:IS_NULLABLE"`
	ColumnDefault *string `gorm:"column:COLUMN_DEFAULT"`
	ColumnComment string  `gorm:"column:COLUMN_COMMENT"`
	Extra         string  `gorm:"column:EXTRA"`
}

func resolveCustomLength(originalLength, customLength int) (int, error) {
	if customLength < originalLength {
		return 0, fmt.Errorf("自定义长度不能小于原字段长度(%d)", originalLength)
	}
	if customLength > maxCustomCharacterLength {
		return 0, fmt.Errorf("自定义长度不能超过%d", maxCustomCharacterLength)
	}
	return customLength, nil
}

func shouldShrinkDeletedStrategyColumn(strategy *model.CnfStrategyModel, sameEncryptionStrategies int64) bool {
	return strategy != nil &&
		strategy.AlgoType == 1 &&
		sameEncryptionStrategies == 1 &&
		strings.Contains(strings.ToLower(strategy.Type), "char")
}

func buildColumnDefaultClause(info strategyColumnInfo, mariaDB bool) string {
	if info.ColumnDefault == nil {
		return ""
	}
	defaultValue := *info.ColumnDefault
	if mariaDB {
		// MariaDB already returns COLUMN_DEFAULT as SQL, including quotes.
		return " DEFAULT " + defaultValue
	}
	if strings.Contains(strings.ToUpper(info.Extra), "DEFAULT_GENERATED") {
		expression := strings.TrimSpace(strings.ReplaceAll(defaultValue, `\'`, `'`))
		upperExpression := strings.ToUpper(expression)
		if strings.HasPrefix(expression, "(") ||
			upperExpression == "CURRENT_TIMESTAMP" ||
			strings.HasPrefix(upperExpression, "CURRENT_TIMESTAMP(") {
			return " DEFAULT " + expression
		}
		return " DEFAULT (" + expression + ")"
	}
	return " DEFAULT " + gorm.QuoteMySQLString(defaultValue)
}

func loadStrategyColumnInfo(db *gormdb.DB, source *model.CnfDataSourceModel, table, column string) (strategyColumnInfo, error) {
	var info strategyColumnInfo
	if isPostgresDataSource(source.Type) {
		schema := strings.TrimSpace(source.Schema)
		if schema == "" {
			schema = "public"
		}
		err := db.Raw(`
			SELECT c.relname AS "TABLE_NAME",
			       a.attname AS "COLUMN_NAME",
			       pg_catalog.format_type(a.atttypid, a.atttypmod) AS "COLUMN_TYPE",
			       CASE WHEN a.attnotnull THEN 'NO' ELSE 'YES' END AS "IS_NULLABLE",
			       pg_catalog.pg_get_expr(d.adbin, d.adrelid) AS "COLUMN_DEFAULT",
			       COALESCE(pg_catalog.col_description(a.attrelid, a.attnum), '') AS "COLUMN_COMMENT",
			       '' AS "EXTRA"
			FROM pg_catalog.pg_attribute a
			JOIN pg_catalog.pg_class c ON c.oid = a.attrelid
			JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
			LEFT JOIN pg_catalog.pg_attrdef d ON d.adrelid = c.oid AND d.adnum = a.attnum
			WHERE n.nspname = ? AND c.relname = ? AND a.attname = ?
			  AND a.attnum > 0 AND NOT a.attisdropped`, schema, table, column).Scan(&info).Error
		return info, err
	}
	err := db.Raw(`
		SELECT TABLE_NAME, COLUMN_NAME, COLUMN_TYPE, IS_NULLABLE, COLUMN_DEFAULT, COLUMN_COMMENT, EXTRA
		FROM INFORMATION_SCHEMA.COLUMNS
		WHERE TABLE_SCHEMA = DATABASE()
		  AND TABLE_NAME = ?
		  AND COLUMN_NAME = ?`, table, column).Scan(&info).Error
	return info, err
}

func strategyColumnDDL(info strategyColumnInfo, source *model.CnfDataSourceModel, mariaDB bool, length int) (string, error) {
	tableName, err := gorm.QuoteIdentifier(info.TableName)
	if err != nil {
		return "", err
	}
	columnName, err := gorm.QuoteIdentifier(info.ColumnName)
	if err != nil {
		return "", err
	}
	if isPostgresDataSource(source.Type) {
		tableName = postgresCloneIdentifier(tableName)
		columnName = postgresCloneIdentifier(columnName)
		return fmt.Sprintf(
			"ALTER TABLE %s ALTER COLUMN %s TYPE VARCHAR(%d)",
			tableName, columnName, length,
		), nil
	}
	nullable := "NOT NULL"
	if info.IsNullable == "YES" {
		nullable = "NULL"
	}
	defaultClause := buildColumnDefaultClause(info, mariaDB)
	commentClause := ""
	if info.ColumnComment != "" {
		commentClause = " COMMENT " + gorm.QuoteMySQLString(info.ColumnComment)
	}
	return fmt.Sprintf(
		"ALTER TABLE %s MODIFY COLUMN %s VARCHAR(%d) %s%s%s",
		tableName, columnName, length, nullable, defaultClause, commentClause,
	), nil
}

func postgresCloneIdentifier(quoted string) string {
	if len(quoted) >= 2 && quoted[0] == '`' && quoted[len(quoted)-1] == '`' {
		value := strings.ReplaceAll(quoted[1:len(quoted)-1], "``", "`")
		return `"` + strings.ReplaceAll(value, `"`, `""`) + `"`
	}
	return quoted
}

func (*Strategy) Add(c *gin.Context) {
	cnfStrategy := model.CnfStrategyModel{}
	type Data struct {
		Table        string `json:"table" gorm:"table"`     // 表名称
		AlgoId       int64  `json:"algo_id" gorm:"algo_id"` // 对
		Columns      string `json:"columns" gorm:"columns"`
		Type         string `json:"type" gorm:"type"`
		Dilatation   int8   `json:"dilatation"`
		CustomLength int    `json:"custom_length"`
		Ext          int8   `json:"ext"`
		M            int64  `json:"m"`
		N            int64  `json:"n"`
		ReplaceChar  string `json:"replace_char"`
		SpecialChar  string `json:"special_char"`
	}
	type Params struct {
		//	Table        string `json:"table" gorm:"table"`                   // 表名称
		DataSourceId     int64  `json:"data_source_id" gorm:"data_source_id"` // 对应cnf_data_source表ID
		Data             []Data `json:"data"`
		ConfirmExpansion bool   `json:"confirm_expansion"` // 用户已确认超过 512 字符的字段扩容
		DryRun           bool   `json:"dry_run"`           // 只返回扩容计划，不写数据库
	}
	var jsonData Params
	if err := c.ShouldBindJSON(&jsonData); err != nil {
		response.Fail(c, consts.ValidatorParamsCheckFailCode, consts.ValidatorParamsCheckFailMsg+err.Error(), "")
		return
	}
	if len(jsonData.Data) > 10 {
		response.Fail(c, consts.ServerOccurredErrorCode, "加密字段一次最多10个", "")
		return
	}
	cnfDataSource := model.CnfDataSourceModel{}
	if cnfDataSource.FindOne(map[string]any{"id": jsonData.DataSourceId}) != nil {
		response.Fail(c, consts.ServerOccurredErrorCode, "数据源不存在", "")
		return
	}
	db, err := gorm.GetDataSourceDB(cnfDataSource.ID, dataSourceDSN(&cnfDataSource))
	if err != nil {
		response.Fail(c, consts.ServerOccurredErrorCode, "数据源错误", "")
		return
	}
	db = db.WithContext(c.Request.Context())
	var databaseVersion string
	if err := db.Raw("SELECT VERSION()").Scan(&databaseVersion).Error; err != nil {
		response.Fail(c, consts.ServerOccurredErrorCode, "查询数据库版本失败", "")
		return
	}
	mariaDB := strings.Contains(strings.ToLower(databaseVersion), "mariadb")
	algo := new(model.CnfAlgoModel)
	algoData := algo.All(nil)
	var algoDataMap = make(map[int64]*model.CnfAlgoModel)
	var algoV = make(map[string]struct{})
	for _, datum := range algoData {
		algoDataMap[datum.ID] = datum
		algoV[datum.Value] = struct{}{}
	}

	add := make([]*model.CnfStrategyModel, len(jsonData.Data))
	timestamp := time.Now().UnixNano() / int64(time.Second)
	seenStrategies := make(map[string]struct{}, len(jsonData.Data))
	ddlStatements := make([]string, 0, len(jsonData.Data))
	expansionPlans := make([]columnExpansionPlan, 0, len(jsonData.Data))
	for k, datum := range jsonData.Data {
		if datum.Dilatation != 0 && datum.Dilatation != 1 && datum.Dilatation != 2 {
			response.Fail(c, consts.ServerOccurredErrorCode, "扩展长度方式参数错误", "")
			return
		}
		add[k] = &model.CnfStrategyModel{
			DataSourceId: jsonData.DataSourceId,
			Table:        datum.Table,
			AlgoId:       datum.AlgoId,
			Columns:      datum.Columns,
			Type:         datum.Type,
			Status:       1,
			CreatedAt:    timestamp,
			UpdatedAt:    timestamp,
			M:            datum.M,
			N:            datum.N,
			ReplaceChar:  datum.ReplaceChar,
			SpecialChar:  datum.SpecialChar,
		}
		var algoMapNM = map[string]struct{}{
			"KEEP_FIRST_N_LAST_M": struct{}{},
			"KEEP_FROM_X_TO_Y":    struct{}{},
			"MASK_FIRST_N_LAST_M": struct{}{},
			"MASK_FROM_X_TO_Y":    struct{}{},
		}
		var algoMap = map[string]struct{}{
			"MASK_BEFORE_SPECIAL_CHARS": struct{}{},
			"MASK_AFTER_SPECIAL_CHARS":  struct{}{},
		}
		var typ int8
		if v, ok := algoDataMap[datum.AlgoId]; !ok {
			response.Fail(c, consts.ServerOccurredErrorCode, fmt.Sprintf("加密算法(%s)参数错误", v.Name), "")
			return
		} else {
			typ = v.Type
			add[k].AlgoType = typ
			if v.Achieve != 1 {
				response.Fail(c, consts.ServerOccurredErrorCode, fmt.Sprintf("算法(%s)未实现", v.Name), "")
				return
			}

			if typ == 2 {
				if datum.ReplaceChar == "" && v.Value != "MD5" {
					add[k].ReplaceChar = "*"
				}
				if _, ok1 := algoMapNM[v.Value]; ok1 {
					if datum.M == 0 || datum.N == 0 {
						response.Fail(c, consts.ServerOccurredErrorCode, fmt.Sprintf("脱敏算法(%s)参数错误", v.Name), "")
						return
					}
					if (v.Value == "KEEP_FROM_X_TO_Y" || v.Value == "MASK_FROM_X_TO_Y") && datum.N > datum.M {
						response.Fail(c, consts.ServerOccurredErrorCode, fmt.Sprintf("脱敏算法(%s)参数错误X必须小于或等于Y", v.Name), "")
						return
					}
				}
				if _, ok1 := algoMap[v.Value]; ok1 {
					if datum.ReplaceChar == "" || datum.SpecialChar == "" {
						response.Fail(c, consts.ServerOccurredErrorCode, fmt.Sprintf("脱敏算法(%s)参数错误", v.Name), "")
						return
					}
				}
			}

		}

		strategyKey := fmt.Sprintf("%d:%s:%s:%d", jsonData.DataSourceId, datum.Table, datum.Columns, typ)
		if _, exists := seenStrategies[strategyKey]; exists || cnfStrategy.Count(map[string]any{
			"data_source_id": jsonData.DataSourceId, "table": datum.Table, "columns": datum.Columns,
		}, typ) != 0 {
			response.Fail(c, consts.ServerOccurredErrorCode, "表"+datum.Table+"字段"+datum.Columns+"已存在", "")
			return
		}
		seenStrategies[strategyKey] = struct{}{}

		flag := true
		if datum.Type == "text" {
			flag = false
		}
		length := 0
		if strings.Contains(datum.Type, "char") || strings.Contains(datum.Type, "text") {
			length = 1
		}
		if length == 0 {
			response.Fail(c, consts.ServerOccurredErrorCode, datum.Columns+"字符类型"+datum.Type+"不支持加密", "")
			return
		}
		if datum.Dilatation != 0 && !(flag == true && typ == 1) {
			response.Fail(c, consts.ServerOccurredErrorCode, "当前字段类型或处理方式不支持扩展长度", "")
			return
		}
		if flag == true && typ == 1 {
			info, err := loadStrategyColumnInfo(db, &cnfDataSource, datum.Table, datum.Columns)
			if err != nil {
				response.Fail(c, consts.ServerOccurredErrorCode, "查询字段结构失败", "")
				return
			}
			if info.TableName == "" || info.ColumnName == "" {
				response.Fail(c, consts.ServerOccurredErrorCode, "表"+datum.Table+"字段"+datum.Columns+"不存在", "")
				return
			}
			re := regexp.MustCompile(`^(.+?)\((\d+)\)$`)
			match := re.FindStringSubmatch(info.ColumnType)

			t := "varchar"
			old := 64
			if len(match) == 3 {
				old, _ = strconv.Atoi(match[2])
				t = match[1]
			}
			likeSupported := algoDataMap[datum.AlgoId].IsSupport == 1
			number, err := fixedExpandedColumnLength(datum.Columns, old, likeSupported, datum.Dilatation, datum.CustomLength)
			if err != nil {
				response.Fail(c, consts.ServerOccurredErrorCode, err.Error(), "")
				return
			}
			//扩
			if datum.Dilatation == 1 || datum.Dilatation == 2 {
				add[k].Number = old
				expansionPlans = append(expansionPlans, columnExpansionPlan{
					Table:                datum.Table,
					Column:               datum.Columns,
					OriginalLength:       old,
					ExpandedLength:       number,
					RequiresConfirmation: expansionRequiresConfirmation(old, number),
				})
				if number != old {
					add[k].Type = fmt.Sprintf(" %s(%v)", t, number)
					ddl, err := strategyColumnDDL(info, &cnfDataSource, mariaDB, number)
					if err != nil {
						response.Fail(c, consts.ServerOccurredErrorCode, "字段名称不合法", "")
						return
					}
					ddlStatements = append(ddlStatements, ddl)
				}
			}
		}

		/*if datum.Ext == 1 {
			m := make([]map[string]any, 0)
			//查询字段是否存在
			db.Raw(fmt.Sprintf("SELECT COLUMN_NAME"+
				" FROM INFORMATION_SCHEMA.COLUMNS WHERE "+
				"TABLE_SCHEMA = '%s' AND TABLE_NAME = '%s' "+
				"AND COLUMN_NAME ='%s'", cnfDataSource.Dbname, datum.Table, datum.Columns+"_like")).Scan(&m)

			//fmt.Println(len(m))
			/*SELECT COLUMN_NAME
			FROM INFORMATION_SCHEMA.COLUMNS
			WHERE TABLE_SCHEMA = 'srun4k' AND TABLE_NAME = 'users' AND COLUMN_NAME = 'user_name'

			//ALTER TABLE users ADD COLUMN gender VARCHAR(10)  COMMENT '备注信息' AFTER age;
			if len(m) == 0 {
				db.Exec(fmt.Sprintf("ALTER TABLE %s ADD COLUMN  %s %s COMMENT '%s' AFTER %s",
					datum.Table, datum.Columns+"_like", datum.Type, datum.Columns+"扩展", datum.Columns))
			}
		}*/
	}
	if jsonData.DryRun {
		response.Success(c, consts.CurdStatusOkMsg, map[string]any{
			"dry_run":               true,
			"expansions":            expansionPlans,
			"requires_confirmation": expansionPlansNeedConfirmation(expansionPlans),
		})
		return
	}
	if !jsonData.ConfirmExpansion {
		if labels := expansionConfirmationLabels(expansionPlans); len(labels) > 0 {
			response.Fail(c, consts.ServerOccurredErrorCode,
				"以下字段扩容后超过 512 字符，请确认后再保存："+strings.Join(labels, "、"), "")
			return
		}
	}
	auditRequestID := strategyAuditRequestID(c)
	if err := writeStrategyAudit(c, auditRequestID, "add_strategy", "before_change", "pending", "", add, ddlStatements); err != nil {
		response.Fail(c, consts.ServerOccurredErrorCode, "写入策略审计日志失败："+err.Error(), "")
		return
	}
	for _, sqlText := range ddlStatements {
		if err := gorm.AlterColumnSync(c.Request.Context(), db, sqlText); err != nil {
			_ = writeStrategyAudit(c, auditRequestID, "add_strategy", "after_change", "failed", err.Error(), add, ddlStatements)
			response.Fail(c, consts.ServerOccurredErrorCode, "字段扩容失败："+err.Error(), "")
			return
		}
	}
	if err := cnfStrategy.Add(add); err != nil {
		_ = writeStrategyAudit(c, auditRequestID, "add_strategy", "after_change", "failed", err.Error(), add, ddlStatements)
		response.Fail(c, consts.CurdCreatFailCode, consts.CurdCreatFailMsg, "")
		return
	}
	if err := applyCurrentConfig(c); err != nil {
		_ = writeStrategyAudit(c, auditRequestID, "add_strategy", "after_change", "failed", err.Error(), add, ddlStatements)
		response.Fail(c, consts.ServerOccurredErrorCode, "策略已保存，但在线加载失败："+err.Error(), "")
		return
	}
	_ = writeStrategyAudit(c, auditRequestID, "add_strategy", "after_change", "succeeded", "", add, ddlStatements)
	response.Success(c, consts.CurdStatusOkMsg, nil)
	return
}

func (*Strategy) Del(c *gin.Context) {
	cnfStrategy := model.CnfStrategyModel{}
	Params := struct {
		Id int64 `form:"id"`
	}{}
	c.BindQuery(&Params)
	cnfStrategy.FindOne(map[string]any{"id": Params.Id})
	if cnfStrategy.ID == 0 {
		response.Fail(c, consts.CurdDeleteFailCode, "策略不存在", "")
		return
	}
	auditRequestID := strategyAuditRequestID(c)
	cnfDataSource := model.CnfDataSourceModel{}
	if cnfDataSource.FindOne(map[string]any{"id": cnfStrategy.DataSourceId}) != nil {
		response.Fail(c, consts.ServerOccurredErrorCode, "数据源不存在", "")
		return
	}
	db, err := gorm.GetDataSourceDB(cnfDataSource.ID, dataSourceDSN(&cnfDataSource))
	if err != nil {
		response.Fail(c, consts.ServerOccurredErrorCode, "数据源错误", "")
		return
	}
	db = db.WithContext(c.Request.Context())
	var databaseVersion string
	if err := db.Raw("SELECT VERSION()").Scan(&databaseVersion).Error; err != nil {
		response.Fail(c, consts.ServerOccurredErrorCode, "查询数据库版本失败", "")
		return
	}
	mariaDB := strings.Contains(strings.ToLower(databaseVersion), "mariadb")
	info, err := loadStrategyColumnInfo(db, &cnfDataSource, cnfStrategy.Table, cnfStrategy.Columns)
	if err != nil {
		response.Fail(c, consts.ServerOccurredErrorCode, "查询字段结构失败", "")
		return
	}
	if info.TableName == "" || info.ColumnName == "" {
		response.Fail(c, consts.ServerOccurredErrorCode, "表"+cnfStrategy.Table+"字段"+cnfStrategy.Columns+"不存在", "")
		return
	}
	shrinkSQL := ""
	if shouldShrinkDeletedStrategyColumn(&cnfStrategy, cnfStrategy.Count(map[string]any{
		"data_source_id": cnfStrategy.DataSourceId,
		"table":          cnfStrategy.Table,
		"columns":        cnfStrategy.Columns,
	}, 1)) {
		if cnfStrategy.Number <= 0 {
			cnfStrategy.Number = 64
		}
		shrinkSQL, err = strategyColumnDDL(info, &cnfDataSource, mariaDB, int(cnfStrategy.Number))
		if err != nil {
			response.Fail(c, consts.ServerOccurredErrorCode, "字段名称不合法", "")
			return
		}
	}
	auditDDL := make([]string, 0, 1)
	if shrinkSQL != "" {
		auditDDL = append(auditDDL, shrinkSQL)
	}
	auditStrategies := []*model.CnfStrategyModel{&cnfStrategy}
	if err := writeStrategyAudit(c, auditRequestID, "delete_strategy", "before_change", "pending", "", auditStrategies, auditDDL); err != nil {
		response.Fail(c, consts.ServerOccurredErrorCode, "写入策略审计日志失败："+err.Error(), "")
		return
	}
	if cnfStrategy.Del(Params.Id) != nil {
		_ = writeStrategyAudit(c, auditRequestID, "delete_strategy", "after_change", "failed", "删除策略记录失败", auditStrategies, auditDDL)
		response.Fail(c, consts.CurdDeleteFailCode, consts.CurdDeleteFailMsg, "")
		return
	}
	if shrinkSQL != "" {
		if err := gorm.AlterColumnSync(c.Request.Context(), db, shrinkSQL); err != nil {
			_ = writeStrategyAudit(c, auditRequestID, "delete_strategy", "after_change", "failed", err.Error(), auditStrategies, auditDDL)
			response.Fail(c, consts.ServerOccurredErrorCode, "策略已删除，但字段缩容失败："+err.Error(), "")
			return
		}
	}
	if err := applyCurrentConfig(c); err != nil {
		_ = writeStrategyAudit(c, auditRequestID, "delete_strategy", "after_change", "failed", err.Error(), auditStrategies, auditDDL)
		response.Fail(c, consts.ServerOccurredErrorCode, "策略已删除，但在线加载失败："+err.Error(), "")
		return
	}
	_ = writeStrategyAudit(c, auditRequestID, "delete_strategy", "after_change", "succeeded", "", auditStrategies, auditDDL)

	response.Success(c, consts.CurdStatusOkMsg, nil)
	return
}

func (*Strategy) Edit(c *gin.Context) {
	cnfStrategy := model.CnfStrategyModel{}
	type JSONData struct {
		Id           int64  `json:"id" gorm:"-"`
		DataSourceId int64  `json:"data_source_id" gorm:"data_source_id"` // 对应cnf_data_source表ID
		Table        string `json:"table" gorm:"table"`                   // 表名称
		Columns      string `json:"columns" gorm:"columns"`               // 列名称
		AlgoId       int64  `json:"algo_id" gorm:"algo_id"`               // 对应cnf_algo表ID
		UpdatedAt    int64  `json:"updated_at" gorm:"updated_at"`         // 更新时间
		Type         string `json:"type" gorm:"type"`                     // 字段类型
		Status       int8   `json:"status" gorm:"status"`
	}
	var jsonData JSONData
	if err := c.ShouldBindJSON(&jsonData); err != nil {
		response.Fail(c, consts.ValidatorParamsCheckFailCode, consts.ValidatorParamsCheckFailMsg+err.Error(), "")
		return
	}
	updates := make(map[string]any)
	if jsonData.DataSourceId != 0 {
		updates["data_source_id"] = jsonData.DataSourceId
	}
	if jsonData.Table != "" {
		updates["table"] = jsonData.Table
	}
	if jsonData.Columns != "" {
		updates["columns"] = jsonData.Columns
	}
	if jsonData.AlgoId != 0 {
		updates["algo_id"] = jsonData.AlgoId
	}
	if jsonData.Type != "" {
		updates["type"] = jsonData.Type
	}
	if jsonData.Status != 0 {
		updates["status"] = jsonData.Status
	}
	if jsonData.UpdatedAt != 0 {
		updates["updated_at"] = jsonData.UpdatedAt
	}
	if len(updates) == 0 {
		response.Fail(c, consts.ValidatorParamsCheckFailCode, "没有可更新的策略字段", "")
		return
	}
	if err := cnfStrategy.Edit(jsonData.Id, updates); err != nil {
		response.Fail(c, consts.CurdUpdateFailCode, consts.CurdUpdateFailMsg+err.Error(), "")
		return
	}
	if err := applyCurrentConfig(c); err != nil {
		response.Fail(c, consts.ServerOccurredErrorCode, "策略已更新，但在线加载失败："+err.Error(), "")
		return
	}
	response.Success(c, consts.CurdStatusOkMsg, nil)
	return
}
