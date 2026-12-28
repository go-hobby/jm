package api

import (
	"data-safe/app/global/consts"
	"data-safe/app/model"
	"data-safe/utils/gorm"
	"data-safe/utils/response"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

type DataSource struct {
}

var dataSourceNamePattern = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_-]*$`)

func isValidDataSourceName(name string) bool {
	return dataSourceNamePattern.MatchString(name)
}

func dataSourceDSN(source *model.CnfDataSourceModel) string {
	switch strings.ToLower(strings.TrimSpace(source.Type)) {
	case "postgres", "postgresql", "pg", "pgx":
		caPath, certPath, keyPath := dataSourceTLSPaths(source)
		return gorm.BuildPostgresDSNWithOptions(
			source.Username,
			source.Password,
			source.Ip,
			source.Port,
			source.Dbname,
			source.Schema,
			"10s",
			source.PostgresSSLMode,
			caPath,
			certPath,
			keyPath,
		)
	}
	return gorm.BuildMysqlDSN(
		source.Username,
		source.Password,
		source.Ip,
		source.Port,
		source.Dbname,
		"10s",
		source.CaPath,
		source.MysqlTLSVersion,
	)
}

func dataSourceTLSPaths(source *model.CnfDataSourceModel) (string, string, string) {
	caPath := strings.TrimSpace(source.CaPath)
	certPath := ""
	keyPath := ""
	if source.TLSCertificateID > 0 {
		if certificate, err := model.FindTLSCertificate(source.TLSCertificateID); err == nil {
			if strings.TrimSpace(certificate.KeyPath) != "" {
				certPath = certificate.CertPath
				keyPath = certificate.KeyPath
			}
			if caPath == "" {
				switch {
				case strings.TrimSpace(certificate.CAPath) != "":
					caPath = certificate.CAPath
				case strings.TrimSpace(certificate.KeyPath) == "":
					caPath = certificate.CertPath
				}
			}
		}
	}
	return caPath, certPath, keyPath
}

func validatePostgresDataSourceTLS(source *model.CnfDataSourceModel) error {
	if !isPostgresDataSource(source.Type) {
		return nil
	}
	mode := strings.ToLower(strings.TrimSpace(source.PostgresSSLMode))
	switch mode {
	case "", "disable", "allow", "prefer", "require", "verify-ca", "verify-full":
	default:
		return fmt.Errorf("不支持的 PostgreSQL SSL 模式 %q", source.PostgresSSLMode)
	}
	caPath, certPath, keyPath := dataSourceTLSPaths(source)
	if source.TLSCertificateID > 0 {
		certificate, err := model.FindTLSCertificate(source.TLSCertificateID)
		if err != nil {
			return fmt.Errorf("关联的 TLS 证书不存在")
		}
		if certificate.NotAfter > 0 && certificate.NotAfter < time.Now().Unix() {
			return fmt.Errorf("关联的 TLS 证书已过期")
		}
	}
	if (certPath == "") != (keyPath == "") {
		return fmt.Errorf("PostgreSQL 客户端证书和私钥必须同时配置")
	}
	if mode == "" {
		if caPath != "" || certPath != "" {
			mode = "verify-full"
		} else {
			mode = "disable"
		}
	}
	if (mode == "disable" || mode == "allow") && (caPath != "" || certPath != "") {
		return fmt.Errorf("PostgreSQL %s 模式不能同时配置证书", mode)
	}
	source.PostgresSSLMode = mode
	return nil
}

func (*DataSource) List(c *gin.Context) {
	Params := struct {
		Page   int    `form:"page"`
		Size   int    `form:"size"`
		Search string `form:"search"`
	}{}
	c.BindQuery(&Params)
	if Params.Page == 0 {
		Params.Page = 1
	}
	if Params.Size == 0 {
		Params.Size = 1000
	}
	cnfDataSource := model.CnfDataSourceModel{}
	data, count := cnfDataSource.GetList(Params.Page, Params.Size, Params.Search)

	response.Success(c, consts.CurdStatusOkMsg, map[string]any{
		"list":  data,
		"count": count,
	})
	return
}

func (*DataSource) Add(c *gin.Context) {
	cnfDataSource := model.CnfDataSourceModel{}
	if c.ShouldBindJSON(&cnfDataSource) != nil {
		response.Fail(c, consts.ValidatorParamsCheckFailCode, consts.ValidatorParamsCheckFailMsg, "")
		return
	}
	if !isValidDataSourceName(cnfDataSource.Name) {
		response.Fail(c, consts.ServerOccurredErrorCode, "数据源名需以英文字母开头，只能包含英文字母、数字、下划线和中划线", "")
		return
	}

	username := cnfDataSource.Username //账号
	password := cnfDataSource.Password //密码
	host := cnfDataSource.Ip           //数据库地址
	port := cnfDataSource.Port         //端口
	Dnname := cnfDataSource.Dbname     //数据库名
	if username == "" {
		response.Fail(c, consts.ValidatorParamsCheckFailCode, "账号不能为空", "")
		return
	}
	if password == "" {
		response.Fail(c, consts.ValidatorParamsCheckFailCode, "密码不能为空", "")
		return
	}
	if host == "" {
		response.Fail(c, consts.ValidatorParamsCheckFailCode, "数据库地址不能为空", "")
		return
	}
	if port == 0 {
		response.Fail(c, consts.ValidatorParamsCheckFailCode, "端口不能为空", "")
		return
	}
	if Dnname == "" {
		response.Fail(c, consts.ValidatorParamsCheckFailCode, "数据库不能为空", "")
		return
	}
	if err := validatePostgresDataSourceTLS(&cnfDataSource); err != nil {
		response.Fail(c, consts.ValidatorParamsCheckFailCode, err.Error(), "")
		return
	}
	if cnfDataSource.FindOne(map[string]any{"name": cnfDataSource.Name}) == nil {
		response.Fail(c, consts.ServerOccurredErrorCode, "数据源名已存在", "")
		return
	}
	if cnfDataSource.FindOne(map[string]any{
		"ip":     cnfDataSource.Ip,
		"port":   cnfDataSource.Port,
		"dbname": cnfDataSource.Dbname,
	}) == nil {
		response.Fail(c, consts.ServerOccurredErrorCode, "数据源已存在", "")
		return
	}

	if err := gorm.TestSqlDriver(cnfDataSource.Type, dataSourceDSN(&cnfDataSource)); err != nil {
		response.Fail(c, consts.ServerOccurredErrorCode, "数据源错误", "")
		return
	}

	err := cnfDataSource.Add(cnfDataSource)
	if err != nil {
		response.Fail(c, consts.CurdCreatFailCode, consts.CurdCreatFailMsg+err.Error(), "")
		return
	}
	response.Success(c, consts.CurdStatusOkMsg, nil)
	return
}

func (*DataSource) Test(c *gin.Context) {
	cnfDataSource := model.CnfDataSourceModel{}

	type JSONData struct {
		Id               int64   `json:"id"`
		Name             string  `json:"name" gorm:"name"`                             // 数据源名称
		Type             string  `json:"type" gorm:"type"`                             // 类型
		Ip               string  `json:"ip" gorm:"ip"`                                 // 数据源IP
		Port             int64   `json:"port" gorm:"port"`                             // 数据源端口
		CreatedAt        int64   `json:"created_at" gorm:"created_at"`                 // 创建时间
		UpdatedAt        int64   `json:"updated_at" gorm:"updated_at"`                 // 更新时间
		Dbname           string  `json:"dbname" gorm:"dbname"`                         // 数据库名称
		Schema           string  `json:"schema" gorm:"schema"`                         // Schema
		CaPath           string  `json:"ca_path" gorm:"ca_path"`                       // CA 证书路径
		TruststorePath   string  `json:"truststore_path" gorm:"truststore_path"`       // ShardingSphere truststore路径
		MysqlTLSVersion  string  `json:"mysql_tls_version" gorm:"mysql_tls_version"`   // MySQL TLS版本
		PostgresSSLMode  string  `json:"postgres_ssl_mode" gorm:"postgres_ssl_mode"`   // PostgreSQL SSL模式
		TLSCertificateID int64   `json:"tls_certificate_id" gorm:"tls_certificate_id"` // 关联TLS证书ID
		Username         string  `json:"username" gorm:"username"`
		Password         *string `json:"password,omitempty" gorm:"password"`
	}
	var jsonData JSONData
	if c.ShouldBindJSON(&jsonData) != nil {
		response.Fail(c, consts.CurdUpdateFailCode, consts.CurdUpdateFailMsg, "")
		return
	}

	if jsonData.Password == nil {
		if err := cnfDataSource.FindOne("id = ?", jsonData.Id); err != nil {
			response.Fail(c, consts.ServerOccurredErrorCode, "数据源不存在", "")
			return
		}
		jsonData.Password = &cnfDataSource.Password
	}
	if jsonData.Password == nil {
		response.Fail(c, consts.ValidatorParamsCheckFailCode, "密码不能为空", "")
		return
	}
	username := jsonData.Username  //账号
	password := *jsonData.Password //密码
	host := jsonData.Ip            //数据库地址
	port := jsonData.Port          //端口
	Dnname := jsonData.Dbname      //数据库名
	if username == "" {
		response.Fail(c, consts.ValidatorParamsCheckFailCode, "用户名不能为空", "")
		return
	}
	if password == "" {
		response.Fail(c, consts.ValidatorParamsCheckFailCode, "密码不能为空", "")
		return
	}
	if host == "" {
		response.Fail(c, consts.ValidatorParamsCheckFailCode, "IP地址不能为空", "")
		return
	}
	if port == 0 {
		response.Fail(c, consts.ValidatorParamsCheckFailCode, "端口不能为空", "")
		return
	}
	if Dnname == "" {
		response.Fail(c, consts.ValidatorParamsCheckFailCode, "数据库不能为空", "")
		return
	}
	testSource := model.CnfDataSourceModel{
		Type:             jsonData.Type,
		Username:         username,
		Password:         password,
		Ip:               host,
		Port:             port,
		Dbname:           Dnname,
		Schema:           jsonData.Schema,
		CaPath:           jsonData.CaPath,
		MysqlTLSVersion:  jsonData.MysqlTLSVersion,
		PostgresSSLMode:  jsonData.PostgresSSLMode,
		TLSCertificateID: jsonData.TLSCertificateID,
	}
	if err := validatePostgresDataSourceTLS(&testSource); err != nil {
		response.Fail(c, consts.ValidatorParamsCheckFailCode, err.Error(), "")
		return
	}
	if err := gorm.TestSqlDriver(testSource.Type, dataSourceDSN(&testSource)); err != nil {
		response.Fail(c, consts.ServerOccurredErrorCode, "数据源错误", "")
		return
	}
	response.Success(c, consts.CurdStatusOkMsg, nil)
	return
}
func (*DataSource) Del(c *gin.Context) {
	cnfDataSource := model.CnfDataSourceModel{}

	Params := struct {
		Id int64 `form:"id"`
	}{}
	c.BindQuery(&Params)
	cnfStrategyModel := model.CnfStrategyModel{}
	cnfStrategyModel.FindOne(map[string]any{"data_source_id": Params.Id, "status": 1})
	if cnfStrategyModel.ID != 0 {
		response.Fail(c, consts.ServerOccurredErrorCode, "数据源已使用", "")
		return
	}
	err := cnfDataSource.Del(Params.Id)
	if err != nil {
		response.Fail(c, consts.CurdDeleteFailCode, consts.CurdDeleteFailMsg, "")
		return
	}
	gorm.CloseDataSourceDB(Params.Id)
	response.Success(c, consts.CurdStatusOkMsg, nil)
	return
}

func (*DataSource) Edit(c *gin.Context) {
	type JSONData struct {
		Id               int64   `json:"id"`
		Name             string  `json:"name" gorm:"name"`                             // 数据源名称
		Type             string  `json:"type" gorm:"type"`                             // 类型
		Ip               string  `json:"ip" gorm:"ip"`                                 // 数据源IP
		Port             int64   `json:"port" gorm:"port"`                             // 数据源端口
		CreatedAt        int64   `json:"created_at" gorm:"created_at"`                 // 创建时间
		UpdatedAt        int64   `json:"updated_at" gorm:"updated_at"`                 // 更新时间
		Dbname           string  `json:"dbname" gorm:"dbname"`                         // 数据库名称
		Schema           string  `json:"schema" gorm:"schema"`                         // Schema
		CaPath           string  `json:"ca_path" gorm:"ca_path"`                       // CA 证书路径
		TruststorePath   string  `json:"truststore_path" gorm:"truststore_path"`       // ShardingSphere truststore路径
		MysqlTLSVersion  string  `json:"mysql_tls_version" gorm:"mysql_tls_version"`   // MySQL TLS版本
		PostgresSSLMode  string  `json:"postgres_ssl_mode" gorm:"postgres_ssl_mode"`   // PostgreSQL SSL模式
		TLSCertificateID int64   `json:"tls_certificate_id" gorm:"tls_certificate_id"` // 关联TLS证书ID
		Username         string  `json:"username" gorm:"username"`
		Password         *string `json:"password,omitempty" gorm:"password"`
	}
	var jsonData JSONData
	if c.ShouldBindJSON(&jsonData) != nil {
		response.Fail(c, consts.CurdUpdateFailCode, consts.CurdUpdateFailMsg, "")
		return
	}
	if !isValidDataSourceName(jsonData.Name) {
		response.Fail(c, consts.ServerOccurredErrorCode, "数据源名需以英文字母开头，只能包含英文字母、数字、下划线和中划线", "")
		return
	}
	existingSource := model.CnfDataSourceModel{}
	if err := existingSource.FindOne("id = ?", jsonData.Id); err != nil {
		response.Fail(c, consts.ServerOccurredErrorCode, "数据源不存在", "")
		return
	}
	duplicate := model.CnfDataSourceModel{}
	if duplicate.FindOne(
		"(name = ? AND id <> ?) OR (ip = ? AND port = ? AND dbname = ? AND id <> ?)",
		jsonData.Name, jsonData.Id, jsonData.Ip, jsonData.Port, jsonData.Dbname, jsonData.Id,
	) == nil {
		response.Fail(c, consts.ServerOccurredErrorCode, "数据源名或数据源已存在", "")
		return
	}
	if jsonData.Password == nil {
		jsonData.Password = &existingSource.Password
	}
	if jsonData.Password == nil {
		response.Fail(c, consts.ValidatorParamsCheckFailCode, "密码不能为空", "")
		return
	}
	username := jsonData.Username  //账号
	password := *jsonData.Password //密码
	host := jsonData.Ip            //数据库地址
	port := jsonData.Port          //端口
	Dnname := jsonData.Dbname      //数据库名
	if username == "" {
		response.Fail(c, consts.ValidatorParamsCheckFailCode, "用户名不能为空", "")
		return
	}
	if host == "" {
		response.Fail(c, consts.ValidatorParamsCheckFailCode, "IP地址不能为空", "")
		return
	}
	if port == 0 {
		response.Fail(c, consts.ValidatorParamsCheckFailCode, "端口不能为空", "")
		return
	}
	if Dnname == "" {
		response.Fail(c, consts.ValidatorParamsCheckFailCode, "数据库不能为空", "")
		return
	}
	testSource := model.CnfDataSourceModel{
		Type:             jsonData.Type,
		Username:         username,
		Password:         password,
		Ip:               host,
		Port:             port,
		Dbname:           Dnname,
		Schema:           jsonData.Schema,
		CaPath:           jsonData.CaPath,
		MysqlTLSVersion:  jsonData.MysqlTLSVersion,
		PostgresSSLMode:  jsonData.PostgresSSLMode,
		TLSCertificateID: jsonData.TLSCertificateID,
	}
	if err := validatePostgresDataSourceTLS(&testSource); err != nil {
		response.Fail(c, consts.ValidatorParamsCheckFailCode, err.Error(), "")
		return
	}
	if err := gorm.TestSqlDriver(testSource.Type, dataSourceDSN(&testSource)); err != nil {
		response.Fail(c, consts.ServerOccurredErrorCode, "数据源错误", "")
		return
	}
	timestamp := time.Now().UnixNano() / int64(time.Second)
	jsonData.UpdatedAt = timestamp
	if err := existingSource.Edit(jsonData.Id, jsonData); err != nil {
		response.Fail(c, consts.CurdDeleteFailCode, consts.CurdUpdateFailMsg, "")
		return
	}
	gorm.CloseDataSourceDB(jsonData.Id)
	response.Success(c, consts.CurdStatusOkMsg, nil)
	return
}

func (*DataSource) Tables(c *gin.Context) {
	cnfDataSource := model.CnfDataSourceModel{}
	Params := struct {
		Id int64 `form:"id"`
	}{}
	c.BindQuery(&Params)
	cnfDataSource.FindOne(map[string]any{"id": Params.Id})
	if cnfDataSource.ID == 0 {
		response.Fail(c, consts.CurdSelectFailCode, consts.CurdSelectFailMsg, "")
		return
	}
	GormDb, err := gorm.GetDataSourceDB(Params.Id, dataSourceDSN(&cnfDataSource))
	if err != nil {
		response.Fail(c, consts.ServerOccurredErrorCode, "数据源("+cnfDataSource.Name+")错误", "")
		return
	}
	data := make([]string, 0)
	if isPostgresDataSource(cnfDataSource.Type) {
		schema := strings.TrimSpace(cnfDataSource.Schema)
		if schema == "" {
			schema = "public"
		}
		err = GormDb.WithContext(c.Request.Context()).
			Raw(`SELECT table_name FROM information_schema.tables WHERE table_schema = ? ORDER BY table_name`, schema).
			Scan(&data).Error
	} else {
		err = GormDb.WithContext(c.Request.Context()).
			Raw(`SELECT TABLE_NAME FROM INFORMATION_SCHEMA.TABLES WHERE TABLE_SCHEMA = DATABASE() ORDER BY TABLE_NAME`).
			Scan(&data).Error
	}
	if err != nil {
		response.Fail(c, consts.CurdSelectFailCode, consts.CurdSelectFailMsg, "")
		return
	}

	response.Success(c, consts.CurdStatusOkMsg, data)
	return

}

func (*DataSource) TableStructure(c *gin.Context) {
	cnfDataSource := model.CnfDataSourceModel{}
	Params := struct {
		Id    int64  `form:"id"`
		Table string `form:"table"`
	}{}
	c.BindQuery(&Params)
	cnfDataSource.FindOne(map[string]any{"id": Params.Id})
	if cnfDataSource.ID == 0 {
		response.Fail(c, consts.CurdSelectFailCode, consts.CurdSelectFailMsg, "")
		return
	}
	if Params.Table == "" {
		response.Fail(c, consts.ServerOccurredErrorCode, "缺少表名称", "")
		return
	}
	GormDb, err := gorm.GetDataSourceDB(Params.Id, dataSourceDSN(&cnfDataSource))
	if err != nil {
		response.Fail(c, consts.ServerOccurredErrorCode, "数据源("+cnfDataSource.Name+")错误", "")
		return
	}

	type TABLE struct {
		Field   string `gorm:"column:field"`
		Type    string `gorm:"column:type"`
		Null    string `gorm:"column:is_null"`
		Comment string `gorm:"column:comment"`
	}
	var tables = make([]TABLE, 0)
	if isPostgresDataSource(cnfDataSource.Type) {
		schema := strings.TrimSpace(cnfDataSource.Schema)
		if schema == "" {
			schema = "public"
		}
		err = GormDb.WithContext(c.Request.Context()).Raw(`
			SELECT a.attname AS field,
			       pg_catalog.format_type(a.atttypid, a.atttypmod) AS type,
			       CASE WHEN a.attnotnull THEN 'NO' ELSE 'YES' END AS is_null,
			       COALESCE(pg_catalog.col_description(a.attrelid, a.attnum), '') AS comment
			FROM pg_catalog.pg_attribute a
			JOIN pg_catalog.pg_class c ON c.oid = a.attrelid
			JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
			WHERE n.nspname = ? AND c.relname = ? AND a.attnum > 0 AND NOT a.attisdropped
			ORDER BY a.attnum`, schema, Params.Table).Scan(&tables).Error
	} else {
		err = GormDb.WithContext(c.Request.Context()).Raw(`
			SELECT COLUMN_NAME AS field, COLUMN_TYPE AS type, IS_NULLABLE AS is_null, COLUMN_COMMENT AS comment
			FROM INFORMATION_SCHEMA.COLUMNS
			WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ?
			ORDER BY ORDINAL_POSITION`, Params.Table).Scan(&tables).Error
	}
	if err != nil {
		response.Fail(c, consts.CurdSelectFailCode, consts.CurdSelectFailMsg, "")
		return
	}
	if len(tables) == 0 {
		response.Fail(c, consts.CurdSelectFailCode, "表不存在", "")
		return
	}
	table := make([]map[string]any, 0)
	for _, t := range tables {
		length := 0
		flag := true
		if strings.Contains(t.Type, "char") || strings.Contains(t.Type, "text") {
			length = 1
		}
		if strings.HasSuffix(t.Field, "_like") {
			flag = false
		}
		if flag {
			table = append(table, map[string]any{
				"name":    t.Field,
				"type":    t.Type,
				"comment": t.Comment,
				"length":  length,
				"isNull":  t.Null,
			})
		}

	}

	response.Success(c, consts.CurdStatusOkMsg, table)
	return

}

func isPostgresDataSource(databaseType string) bool {
	switch strings.ToLower(strings.TrimSpace(databaseType)) {
	case "postgres", "postgresql", "pg", "pgx":
		return true
	default:
		return false
	}
}
