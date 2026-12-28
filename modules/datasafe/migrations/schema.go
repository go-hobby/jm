package migrations

import (
	"fmt"
	"time"

	"gorm.io/gorm"
)

type cnfAlgo struct {
	ID          int64  `gorm:"column:id;primaryKey;autoIncrement"`
	Name        string `gorm:"column:name;size:32;not null"`
	Value       string `gorm:"column:value;size:64;not null"`
	Keys        string `gorm:"column:keys;size:128;not null"`
	CreatedUnix int64  `gorm:"column:created_at;not null"`
	UpdatedUnix int64  `gorm:"column:updated_at;not null"`
	IsSupport   int8   `gorm:"column:is_support;not null;default:2"`
	Type        int8   `gorm:"column:type;not null;default:1"`
	Desc        string `gorm:"column:desc;size:255;not null;default:''"`
	Default     int8   `gorm:"column:default;not null;default:1"`
	Achieve     int8   `gorm:"column:achieve;not null;default:1"`
}

func (*cnfAlgo) TableName() string { return "cnf_algo" }

type cnfDataSource struct {
	ID               int64  `gorm:"column:id;primaryKey;autoIncrement"`
	Name             string `gorm:"column:name;size:32;not null;uniqueIndex:uniq_cnf_data_source_name"`
	Type             string `gorm:"column:type;size:32;not null;default:'mysql'"`
	IP               string `gorm:"column:ip;size:64;not null;default:'127.0.0.1'"`
	Port             int64  `gorm:"column:port;not null;default:3506"`
	CreatedUnix      int64  `gorm:"column:created_at;not null"`
	UpdatedUnix      int64  `gorm:"column:updated_at;not null"`
	DBName           string `gorm:"column:dbname;size:64;not null;default:'srun4k'"`
	SchemaName       string `gorm:"column:schema;size:64;not null;default:''"`
	Username         string `gorm:"column:username;size:255;not null"`
	Password         string `gorm:"column:password;size:255;not null"`
	CAPath           string `gorm:"column:ca_path;size:512;not null;default:''"`
	TruststorePath   string `gorm:"column:truststore_path;size:512;not null;default:''"`
	MySQLTLSVersion  string `gorm:"column:mysql_tls_version;size:32;not null;default:''"`
	PostgresSSLMode  string `gorm:"column:postgres_ssl_mode;size:32;not null;default:''"`
	TLSCertificateID int64  `gorm:"column:tls_certificate_id;not null;default:0"`
}

func (*cnfDataSource) TableName() string { return "cnf_data_source" }

type cnfShardingSphere struct {
	ID                int64  `gorm:"column:id;primaryKey;autoIncrement"`
	Username          string `gorm:"column:username;size:32;not null;uniqueIndex:uniq_cnf_sharding_sphere_username"`
	Password          string `gorm:"column:password;size:64;not null"`
	CreatedUnix       int64  `gorm:"column:created_at;not null"`
	UpdatedUnix       int64  `gorm:"column:updated_at;not null"`
	Name              string `gorm:"column:name;size:32;not null"`
	DataSourceID      int64  `gorm:"column:data_source_id;not null"`
	DataSourceIDsJSON string `gorm:"column:data_source_ids;type:text"`
	WhiteList         string `gorm:"column:white_list;type:text"`
	BlackList         string `gorm:"column:black_list;type:text"`
}

func (*cnfShardingSphere) TableName() string { return "cnf_sharding_sphere" }

type cnfStrategy struct {
	ID           int64  `gorm:"column:id;primaryKey;autoIncrement"`
	DataSourceID int64  `gorm:"column:data_source_id;not null;index:idx_strategy_source_table_column,priority:1"`
	SourceTable  string `gorm:"column:table;size:64;not null;index:idx_strategy_source_table_column,priority:2"`
	ColumnName   string `gorm:"column:columns;size:64;not null;index:idx_strategy_source_table_column,priority:3"`
	AlgoID       int64  `gorm:"column:algo_id;not null"`
	CreatedUnix  int64  `gorm:"column:created_at;not null"`
	UpdatedUnix  int64  `gorm:"column:updated_at;not null"`
	FieldType    string `gorm:"column:type;size:32;not null"`
	Number       int    `gorm:"column:number;not null;default:0"`
	Status       int8   `gorm:"column:status;not null;default:1"`
	DataCount    int64  `gorm:"column:data_count;not null;default:0"`
	N            int64  `gorm:"column:n;not null;default:0"`
	M            int64  `gorm:"column:m;not null;default:0"`
	SpecialChar  string `gorm:"column:special_char;size:10"`
	ReplaceChar  string `gorm:"column:replace_char;size:10"`
	AlgoType     int8   `gorm:"column:algo_type;not null;default:1"`
}

func (*cnfStrategy) TableName() string { return "cnf_strategy" }

type cnfStrategyAuditLog struct {
	ID             int64     `gorm:"column:id;primaryKey;autoIncrement"`
	RequestID      string    `gorm:"column:request_id;size:64;not null;index:idx_strategy_audit_request"`
	Operation      string    `gorm:"column:operation;size:32;not null;index:idx_strategy_audit_operation_result,priority:1"`
	Phase          string    `gorm:"column:phase;size:32;not null"`
	Result         string    `gorm:"column:result;size:16;not null;index:idx_strategy_audit_operation_result,priority:2"`
	ErrorMessage   string    `gorm:"column:error_message;type:text"`
	ActorUserID    int64     `gorm:"column:actor_user_id;not null;default:0"`
	ActorRoleID    int64     `gorm:"column:actor_role_id;not null;default:0"`
	ActorIP        string    `gorm:"column:actor_ip;size:64;not null;default:''"`
	StrategiesJSON string    `gorm:"column:strategies_json;type:text;not null"`
	AlgorithmsJSON string    `gorm:"column:algorithms_json;type:text;not null"`
	DDLJSON        string    `gorm:"column:ddl_json;type:text;not null"`
	CreatedAt      time.Time `gorm:"column:created_at;not null;index:idx_strategy_audit_time"`
}

func (*cnfStrategyAuditLog) TableName() string { return "cnf_strategy_audit_log" }

type cnfTask struct {
	ID           int64  `gorm:"column:id;primaryKey;autoIncrement"`
	TaskID       string `gorm:"column:task_id;size:64;uniqueIndex:uniq_cnf_task_task_id"`
	Type         int8   `gorm:"column:type;not null;default:1"`
	AlgoID       int64  `gorm:"column:algo_id;not null"`
	CreatedUnix  int64  `gorm:"column:created_at;not null"`
	UpdatedUnix  int64  `gorm:"column:updated_at;not null"`
	DataCount    int64  `gorm:"column:data_count;not null;default:0"`
	Status       int8   `gorm:"column:status;not null;default:1"`
	DataSourceID int64  `gorm:"column:data_source_id;not null"`
	StrategyIDs  string `gorm:"column:strategy_ids;size:1024;not null"`
	Progress     string `gorm:"column:prop;size:64"`
	Duration     int64  `gorm:"column:duration;not null;default:0"`
}

func (*cnfTask) TableName() string { return "cnf_task" }

type cnfBackupSchedule struct {
	ID             int64  `gorm:"column:id;primaryKey;autoIncrement"`
	DataSourceID   int64  `gorm:"column:data_source_id;not null;uniqueIndex:uniq_cnf_backup_schedule_source"`
	Enabled        int8   `gorm:"column:enabled;not null;default:0"`
	CronExpression string `gorm:"column:cron_expression;size:64;not null;default:'0 2 * * *'"`
	RetentionDays  int    `gorm:"column:retention_days;not null;default:30"`
	LastRunAt      int64  `gorm:"column:last_run_at;not null;default:0"`
	NextRunAt      int64  `gorm:"column:next_run_at;not null;default:0;index:idx_cnf_backup_schedule_next_run"`
	LastStatus     int8   `gorm:"column:last_status;not null;default:0"`
	LastMessage    string `gorm:"column:last_message;size:500;not null;default:''"`
	CreatedUnix    int64  `gorm:"column:created_at;not null"`
	UpdatedUnix    int64  `gorm:"column:updated_at;not null"`
}

func (*cnfBackupSchedule) TableName() string { return "cnf_backup_schedule" }

type cnfBackupRecord struct {
	ID             int64  `gorm:"column:id;primaryKey;autoIncrement"`
	DataSourceID   int64  `gorm:"column:data_source_id;not null;index:idx_cnf_backup_record_source"`
	FileName       string `gorm:"column:file_name;size:255;not null;uniqueIndex:uniq_cnf_backup_record_file_name"`
	FileSize       int64  `gorm:"column:file_size;not null;default:0"`
	TriggerType    string `gorm:"column:trigger_type;size:16;not null"`
	Status         int8   `gorm:"column:status;not null;default:1"`
	ErrorMessage   string `gorm:"column:error_message;type:text"`
	TablesJSON     string `gorm:"column:tables_json;type:text"`
	RestoreStatus  int8   `gorm:"column:restore_status;not null;default:0"`
	RestoreMessage string `gorm:"column:restore_message;type:text"`
	StartedAt      int64  `gorm:"column:started_at;not null;default:0"`
	CompletedAt    int64  `gorm:"column:completed_at;not null;default:0"`
	RestoredAt     int64  `gorm:"column:restored_at;not null;default:0"`
	Duration       int64  `gorm:"column:duration;not null;default:0"`
	CreatedUnix    int64  `gorm:"column:created_at;not null"`
}

func (*cnfBackupRecord) TableName() string { return "cnf_backup_record" }

type cnfTaskErrorLog struct {
	ID            int64  `gorm:"column:id;primaryKey;autoIncrement"`
	TaskID        string `gorm:"column:task_id;size:64;not null;uniqueIndex:uniq_task_error_task_key,priority:1"`
	ErrorKey      string `gorm:"column:error_key;size:64;not null;uniqueIndex:uniq_task_error_task_key,priority:2"`
	ErrorCode     int    `gorm:"column:error_code;not null;default:0"`
	Category      string `gorm:"column:category;size:64;not null;default:''"`
	ErrorMessage  string `gorm:"column:error_message;type:text;not null"`
	OperationName string `gorm:"column:operation_name;size:255;not null;default:''"`
	SampleSQL     string `gorm:"column:sample_sql;type:text"`
	Occurrences   int64  `gorm:"column:occurrences;not null;default:0"`
	FirstSeenAt   int64  `gorm:"column:first_seen_at;not null;default:0"`
	LastSeenAt    int64  `gorm:"column:last_seen_at;not null;default:0;index:idx_task_error_last_seen,priority:1"`
}

func (*cnfTaskErrorLog) TableName() string { return "cnf_task_error_log" }

type cnfProxySetting struct {
	ID                       int64  `gorm:"column:id;primaryKey"`
	ProxyPort                int    `gorm:"column:proxy_port;not null;default:3307"`
	SQLShow                  int8   `gorm:"column:sql_show;not null;default:0"`
	SystemLogLevel           string `gorm:"column:system_log_level;size:16;not null;default:'ERROR'"`
	CommandExecutorSize      int    `gorm:"column:command_executor_size;not null;default:0"`
	ProxyServerVersion       string `gorm:"column:proxy_server_version;size:128;not null;default:''"`
	ProxyServerVersionSuffix string `gorm:"column:proxy_server_version_suffix;size:255;not null;default:''"`
	SQLAuditStorage          string `gorm:"column:sql_audit_storage;size:16;not null;default:'mysql'"`
	ClickHouseURL            string `gorm:"column:clickhouse_url;size:512;not null;default:''"`
	ClickHouseDatabase       string `gorm:"column:clickhouse_database;size:64;not null;default:'jm_audit'"`
	ClickHouseUsername       string `gorm:"column:clickhouse_username;size:128;not null;default:''"`
	ClickHousePassword       string `gorm:"column:clickhouse_password;size:255;not null;default:''"`
	PostgreSQLAuditHost      string `gorm:"column:postgres_audit_host;size:255;not null;default:''"`
	PostgreSQLAuditPort      int    `gorm:"column:postgres_audit_port;not null;default:5432"`
	PostgreSQLAuditDatabase  string `gorm:"column:postgres_audit_database;size:64;not null;default:'ss_config'"`
	PostgreSQLAuditSchema    string `gorm:"column:postgres_audit_schema;size:64;not null;default:'public'"`
	PostgreSQLAuditUsername  string `gorm:"column:postgres_audit_username;size:128;not null;default:''"`
	PostgreSQLAuditPassword  string `gorm:"column:postgres_audit_password;size:255;not null;default:''"`
	PostgreSQLAuditSSLMode   string `gorm:"column:postgres_audit_ssl_mode;size:32;not null;default:'prefer'"`
	PostgreSQLAuditCAPath    string `gorm:"column:postgres_audit_ca_path;size:512;not null;default:''"`
	RecordTechnicalSQL       bool   `gorm:"column:record_technical_sql;not null;default:false"`
	DataSourceMaxPoolSize    int    `gorm:"column:datasource_max_pool_size;not null;default:64"`
	CreatedUnix              int64  `gorm:"column:created_at;not null"`
	UpdatedUnix              int64  `gorm:"column:updated_at;not null"`
}

func (*cnfProxySetting) TableName() string { return "cnf_proxy_setting" }

type cnfTLSCertificate struct {
	ID          int64  `gorm:"column:id;primaryKey;autoIncrement"`
	Name        string `gorm:"column:name;size:128;not null;uniqueIndex"`
	Source      string `gorm:"column:source;size:16;not null;default:'generated'"`
	CertPath    string `gorm:"column:cert_path;size:512;not null;default:''"`
	KeyPath     string `gorm:"column:key_path;size:512;not null;default:''"`
	CAPath      string `gorm:"column:ca_path;size:512;not null;default:''"`
	Subject     string `gorm:"column:subject;size:255;not null;default:''"`
	Issuer      string `gorm:"column:issuer;size:255;not null;default:''"`
	SANs        string `gorm:"column:sans;size:1024;not null;default:''"`
	Fingerprint string `gorm:"column:fingerprint;size:128;not null;default:''"`
	NotBefore   int64  `gorm:"column:not_before;not null;default:0"`
	NotAfter    int64  `gorm:"column:not_after;not null;default:0"`
	CreatedAt   int64  `gorm:"column:created_at;not null;default:0"`
	UpdatedAt   int64  `gorm:"column:updated_at;not null;default:0"`
}

func (*cnfTLSCertificate) TableName() string { return "cnf_tls_certificate" }

type cnfTLSSetting struct {
	ID                     int64  `gorm:"column:id;primaryKey"`
	FrontendConfigured     int8   `gorm:"column:frontend_configured;not null;default:1"`
	FrontendCertificateID  int64  `gorm:"column:frontend_certificate_id;not null;default:0"`
	FrontendAllowPlaintext int8   `gorm:"column:frontend_allow_plaintext;not null;default:0"`
	FrontendMinVersion     string `gorm:"column:frontend_min_version;size:16;not null;default:'TLSv1.2'"`
	UpdatedAt              int64  `gorm:"column:updated_at;not null;default:0"`
}

func (*cnfTLSSetting) TableName() string { return "cnf_tls_setting" }

type rabcMenu struct {
	ID          int64  `gorm:"column:id;primaryKey;autoIncrement"`
	Name        string `gorm:"column:name;size:128;not null"`
	Parent      int64  `gorm:"column:parent"`
	Path        string `gorm:"column:path;size:255"`
	URL         string `gorm:"column:url;size:255"`
	Order       int64  `gorm:"column:order"`
	CreatedUnix int64  `gorm:"column:created_at;not null"`
	Icon        string `gorm:"column:icon;size:255"`
	Method      string `gorm:"column:method;size:255"`
	IsMenu      int8   `gorm:"column:is_menu;default:0"`
}

func (*rabcMenu) TableName() string { return "rabc_menu" }

type rabcPermission struct {
	ID          int64  `gorm:"column:id;primaryKey;autoIncrement"`
	RoleID      int64  `gorm:"column:role_id;not null"`
	MenuIDs     string `gorm:"column:menu_ids;size:2048;not null"`
	CreatedUnix int64  `gorm:"column:created_at;not null"`
	Description string `gorm:"column:description;size:200"`
}

func (*rabcPermission) TableName() string { return "rabc_permission" }

type rabcRole struct {
	ID          int64  `gorm:"column:id;primaryKey;autoIncrement"`
	Name        string `gorm:"column:name;size:100;not null"`
	CreatedUnix int64  `gorm:"column:created_at;not null"`
	Description string `gorm:"column:description;size:200"`
}

func (*rabcRole) TableName() string { return "rabc_role" }

type ssCount struct {
	Key         string `gorm:"column:key;size:64;primaryKey"` // GORM quotes "key" for every dialect.
	Value       int64  `gorm:"column:value;not null"`
	CreatedUnix int64  `gorm:"column:created_at;not null"`
	UpdatedUnix int64  `gorm:"column:updated_at;not null"`
}

func (*ssCount) TableName() string { return "ss_count" }

type ssCountTime struct {
	ID          int64  `gorm:"column:id;primaryKey;autoIncrement"`
	Key         string `gorm:"column:key;size:32;not null;uniqueIndex:uniq_ss_count_time_key_created,priority:1"`
	Value       int64  `gorm:"column:value;not null"`
	CreatedUnix int64  `gorm:"column:created_at;not null;uniqueIndex:uniq_ss_count_time_key_created,priority:2"`
}

func (*ssCountTime) TableName() string { return "ss_count_time" }

type ssUser struct {
	ID          int64  `gorm:"column:id;primaryKey;autoIncrement"`
	Username    string `gorm:"column:username;size:32;not null;uniqueIndex:uniq_ss_user_username"`
	RealName    string `gorm:"column:real_name;size:32"`
	Password    string `gorm:"column:password;size:255;not null"`
	CreatedUnix int64  `gorm:"column:created_at;not null"`
	UpdatedUnix int64  `gorm:"column:updated_at;not null"`
	UserRole    int64  `gorm:"column:user_role;not null;default:2"`
	Status      int8   `gorm:"column:status;not null;default:1"`
}

func (*ssUser) TableName() string { return "ss_user" }

type ssLicense struct {
	LicenseCode string `gorm:"column:license_code;size:255"`
	ID          int64  `gorm:"column:id;primaryKey;autoIncrement"`
	CreatedUnix int64  `gorm:"column:created_at;not null;default:0"`
	MachineID   string `gorm:"column:machine_id;size:255"`
}

func (*ssLicense) TableName() string { return "ss_license" }

func dataSafeSchemaModels() []any {
	return []any{
		&cnfAlgo{},
		&cnfDataSource{},
		&cnfShardingSphere{},
		&cnfStrategy{},
		&cnfStrategyAuditLog{},
		&cnfTask{},
		&cnfBackupSchedule{},
		&cnfBackupRecord{},
		&cnfTaskErrorLog{},
		&cnfProxySetting{},
		&cnfTLSCertificate{},
		&cnfTLSSetting{},
		&rabcMenu{},
		&rabcPermission{},
		&rabcRole{},
		&ssCount{},
		&ssCountTime{},
		&ssUser{},
		&ssLicense{},
	}
}

func createDataSafeSchema(db *gorm.DB) error {
	for _, model := range dataSafeSchemaModels() {
		if err := createTableIfMissing(db, model); err != nil {
			return err
		}
	}
	return nil
}

func createTableIfMissing(db *gorm.DB, model any) error {
	if db.Migrator().HasTable(model) {
		return nil
	}
	if err := db.Migrator().CreateTable(model); err != nil {
		return fmt.Errorf("create table %T: %w", model, err)
	}
	return applyModelColumnComments(db, model)
}

func addColumnIfMissing(db *gorm.DB, model any, field string) error {
	if db.Migrator().HasColumn(model, field) {
		return nil
	}
	if err := db.Migrator().AddColumn(model, field); err != nil {
		return fmt.Errorf("add column %T.%s: %w", model, field, err)
	}
	return nil
}

func dropColumnIfExists(db *gorm.DB, model any, field string) error {
	if !db.Migrator().HasColumn(model, field) {
		return nil
	}
	if err := db.Migrator().DropColumn(model, field); err != nil {
		return fmt.Errorf("drop column %T.%s: %w", model, field, err)
	}
	return nil
}

func alignExistingSchema(db *gorm.DB) error {
	columns := []struct {
		model any
		field string
	}{
		{&cnfDataSource{}, "CAPath"},
		{&cnfDataSource{}, "TruststorePath"},
		{&cnfDataSource{}, "MySQLTLSVersion"},
		{&cnfShardingSphere{}, "WhiteList"},
		{&cnfShardingSphere{}, "DataSourceIDsJSON"},
		{&cnfStrategy{}, "Number"},
		{&cnfTask{}, "Duration"},
		{&cnfProxySetting{}, "ProxyPort"},
		{&cnfProxySetting{}, "ProxyServerVersion"},
		{&cnfProxySetting{}, "ProxyServerVersionSuffix"},
	}
	for _, column := range columns {
		if err := addColumnIfMissing(db, column.model, column.field); err != nil {
			return err
		}
	}
	return nil
}
