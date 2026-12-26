package model

const (
	BackupTriggerSchedule = "schedule"
	BackupTriggerManual   = "manual"

	BackupStatusRunning int8 = 1
	BackupStatusSuccess int8 = 2
	BackupStatusFailed  int8 = 3

	RestoreStatusNone    int8 = 0
	RestoreStatusRunning int8 = 1
	RestoreStatusSuccess int8 = 2
	RestoreStatusFailed  int8 = 3
)

// CnfBackupScheduleModel stores the source-database backup policy for one
// DataSafe data source.
type CnfBackupScheduleModel struct {
	ID             int64  `json:"id" gorm:"column:id;primaryKey;autoIncrement"`
	DataSourceID   int64  `json:"data_source_id" gorm:"column:data_source_id;not null;uniqueIndex:uniq_cnf_backup_schedule_source"`
	Enabled        int8   `json:"enabled" gorm:"column:enabled;not null;default:0"`
	CronExpression string `json:"cron_expression" gorm:"column:cron_expression;size:64;not null;default:'0 2 * * *'"`
	RetentionDays  int    `json:"retention_days" gorm:"column:retention_days;not null;default:30"`
	LastRunAt      int64  `json:"last_run_at" gorm:"column:last_run_at;not null;default:0"`
	NextRunAt      int64  `json:"next_run_at" gorm:"column:next_run_at;not null;default:0;index:idx_cnf_backup_schedule_next_run"`
	LastStatus     int8   `json:"last_status" gorm:"column:last_status;not null;default:0"`
	LastMessage    string `json:"last_message" gorm:"column:last_message;size:500;not null;default:''"`
	CreatedAt      int64  `json:"created_at" gorm:"column:created_at;not null"`
	UpdatedAt      int64  `json:"updated_at" gorm:"column:updated_at;not null"`
}

func (*CnfBackupScheduleModel) TableName() string {
	return "cnf_backup_schedule"
}

// CnfBackupRecordModel is one full source-database backup file.
type CnfBackupRecordModel struct {
	ID             int64  `json:"id" gorm:"column:id;primaryKey;autoIncrement"`
	DataSourceID   int64  `json:"data_source_id" gorm:"column:data_source_id;not null;index:idx_cnf_backup_record_source"`
	FileName       string `json:"file_name" gorm:"column:file_name;size:255;not null;uniqueIndex:uniq_cnf_backup_record_file_name"`
	FileSize       int64  `json:"file_size" gorm:"column:file_size;not null;default:0"`
	TriggerType    string `json:"trigger_type" gorm:"column:trigger_type;size:16;not null"`
	Status         int8   `json:"status" gorm:"column:status;not null;default:1"`
	ErrorMessage   string `json:"error_message" gorm:"column:error_message;type:text"`
	TablesJSON     string `json:"-" gorm:"column:tables_json;type:text"`
	RestoreStatus  int8   `json:"restore_status" gorm:"column:restore_status;not null;default:0"`
	RestoreMessage string `json:"restore_message" gorm:"column:restore_message;type:text"`
	StartedAt      int64  `json:"started_at" gorm:"column:started_at;not null;default:0"`
	CompletedAt    int64  `json:"completed_at" gorm:"column:completed_at;not null;default:0"`
	RestoredAt     int64  `json:"restored_at" gorm:"column:restored_at;not null;default:0"`
	Duration       int64  `json:"duration" gorm:"column:duration;not null;default:0"`
	CreatedAt      int64  `json:"created_at" gorm:"column:created_at;not null"`

	DataSourceName string   `json:"data_source_name" gorm:"-"`
	StatusStr      string   `json:"status_str" gorm:"-"`
	RestoreStr     string   `json:"restore_str" gorm:"-"`
	Tables         []string `json:"tables" gorm:"-"`
	Scope          any      `json:"scope" gorm:"-"`
}

func (*CnfBackupRecordModel) TableName() string {
	return "cnf_backup_record"
}
