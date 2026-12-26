package model

import (
	"crypto/sha256"
	"data-safe/app/global/variable"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	mysqlDriver "github.com/go-sql-driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// CnfTaskErrorLogModel is an aggregated execution error for one task.
// Repeated errors share TaskID and ErrorKey, while Occurrences records how
// many source rows produced the same failure.
type CnfTaskErrorLogModel struct {
	ID            int64  `json:"id" gorm:"column:id;primaryKey;autoIncrement"`
	TaskID        string `json:"task_id" gorm:"column:task_id;size:64;not null;uniqueIndex:uniq_task_error_task_key,priority:1"`
	ErrorKey      string `json:"error_key" gorm:"column:error_key;size:64;not null;uniqueIndex:uniq_task_error_task_key,priority:2"`
	ErrorCode     int    `json:"error_code" gorm:"column:error_code;not null;default:0"`
	Category      string `json:"category" gorm:"column:category;size:64;not null;default:''"`
	ErrorMessage  string `json:"error_message" gorm:"column:error_message;type:text;not null"`
	OperationName string `json:"operation_name" gorm:"column:operation_name;size:255;not null;default:''"`
	SampleSQL     string `json:"sample_sql" gorm:"column:sample_sql;type:text"`
	Occurrences   int64  `json:"occurrences" gorm:"column:occurrences;not null;default:0"`
	FirstSeenAt   int64  `json:"first_seen_at" gorm:"column:first_seen_at;not null;default:0"`
	LastSeenAt    int64  `json:"last_seen_at" gorm:"column:last_seen_at;not null;default:0;index:idx_task_error_last_seen,priority:1"`
}

func (*CnfTaskErrorLogModel) TableName() string {
	return "cnf_task_error_log"
}

type TaskErrorAggregate struct {
	ErrorKey      string
	ErrorCode     int
	Category      string
	ErrorMessage  string
	OperationName string
	SampleSQL     string
	Occurrences   int64
}

var (
	gormInitErrorPrefix = regexp.MustCompile(`(?is)failed to initialize database,\s*got error\s+`)
	mysqlErrorPrefix    = regexp.MustCompile(`^Error\s+(\d{4})\s+\([^)]*\):\s*`)
	rowNumberPattern    = regexp.MustCompile(`(?i)\bat row\s+\d+\b`)
	duplicateEntryValue = regexp.MustCompile(`(?i)(duplicate entry\s+)'[^']*'`)
	dsnCredentials      = regexp.MustCompile(`://[^:@/\s]+:[^@/\s]+@`)
	passwordParameter   = regexp.MustCompile(`(?i)(password\s*=\s*)[^&\s]+`)
	whitespacePattern   = regexp.MustCompile(`\s+`)
)

func BuildTaskErrorAggregate(category, operationName, sampleSQL string, cause error, occurrences int64) TaskErrorAggregate {
	if occurrences <= 0 {
		occurrences = 1
	}
	code, message := normalizeTaskError(cause)
	category = truncateRunes(strings.TrimSpace(category), 64)
	if category == "" {
		category = "执行错误"
	}
	operationName = truncateRunes(strings.TrimSpace(operationName), 255)
	sampleSQL = truncateRunes(strings.TrimSpace(sampleSQL), 4000)
	keySource := fmt.Sprintf("%d|%s|%s|%s", code, category, operationName, message)
	sum := sha256.Sum256([]byte(keySource))
	return TaskErrorAggregate{
		ErrorKey:      hex.EncodeToString(sum[:]),
		ErrorCode:     code,
		Category:      category,
		ErrorMessage:  message,
		OperationName: operationName,
		SampleSQL:     sampleSQL,
		Occurrences:   occurrences,
	}
}

func RecordTaskError(taskID, category, operationName, sampleSQL string, cause error) error {
	return SaveTaskErrorAggregate(
		taskID,
		BuildTaskErrorAggregate(category, operationName, sampleSQL, cause, 1),
	)
}

func SaveTaskErrorAggregate(taskID string, aggregate TaskErrorAggregate) error {
	if variable.GormDb == nil {
		return errors.New("数据库未初始化")
	}
	taskID = strings.TrimSpace(taskID)
	if taskID == "" || aggregate.ErrorKey == "" {
		return errors.New("任务错误日志参数不完整")
	}
	if aggregate.Occurrences <= 0 {
		aggregate.Occurrences = 1
	}
	now := time.Now().Unix()
	row := CnfTaskErrorLogModel{
		TaskID:        taskID,
		ErrorKey:      aggregate.ErrorKey,
		ErrorCode:     aggregate.ErrorCode,
		Category:      aggregate.Category,
		ErrorMessage:  aggregate.ErrorMessage,
		OperationName: aggregate.OperationName,
		SampleSQL:     aggregate.SampleSQL,
		Occurrences:   aggregate.Occurrences,
		FirstSeenAt:   now,
		LastSeenAt:    now,
	}
	return variable.GormDb.Clauses(clause.OnConflict{
		Columns: []clause.Column{
			{Name: "task_id"},
			{Name: "error_key"},
		},
		DoUpdates: clause.Assignments(map[string]any{
			"occurrences":    gorm.Expr("occurrences + ?", aggregate.Occurrences),
			"error_message":  aggregate.ErrorMessage,
			"operation_name": aggregate.OperationName,
			"sample_sql":     aggregate.SampleSQL,
			"last_seen_at":   now,
		}),
	}).Create(&row).Error
}

func ListTaskErrors(taskID string) []CnfTaskErrorLogModel {
	var logs []CnfTaskErrorLogModel
	if variable.GormDb == nil || strings.TrimSpace(taskID) == "" {
		return logs
	}
	variable.GormDb.Where("task_id = ?", taskID).
		Order("occurrences DESC, last_seen_at DESC").
		Find(&logs)
	return logs
}

func DeleteTaskErrors(taskID string) error {
	if variable.GormDb == nil || strings.TrimSpace(taskID) == "" {
		return nil
	}
	return variable.GormDb.Where("task_id = ?", taskID).
		Delete(&CnfTaskErrorLogModel{}).Error
}

func RecoverInterruptedTasks() {
	if variable.GormDb == nil {
		return
	}
	var tasks []CnfTaskModel
	if err := variable.GormDb.Where("status = ?", TaskStatusRunning).Find(&tasks).Error; err != nil {
		return
	}
	for index := range tasks {
		task := &tasks[index]
		_ = RecordTaskError(
			task.TaskId,
			"任务中断",
			"服务启动检查",
			"",
			errors.New("服务重启，任务执行被中断"),
		)
		variable.GormDb.Model(new(CnfTaskModel)).
			Where("id = ? AND status = ?", task.ID, TaskStatusRunning).
			UpdateColumns(map[string]any{
				"status":     TaskStatusError,
				"prop":       "1.00",
				"updated_at": time.Now().Unix(),
			})
	}
}

func normalizeTaskError(cause error) (int, string) {
	if cause == nil {
		return 0, "未知错误"
	}
	code := 0
	message := strings.TrimSpace(cause.Error())
	var mysqlError *mysqlDriver.MySQLError
	if errors.As(cause, &mysqlError) {
		code = int(mysqlError.Number)
		message = mysqlError.Message
	}
	message = gormInitErrorPrefix.ReplaceAllString(message, "")
	if match := mysqlErrorPrefix.FindStringSubmatch(message); len(match) == 2 {
		if code == 0 {
			code, _ = strconv.Atoi(match[1])
		}
		message = strings.TrimSpace(mysqlErrorPrefix.ReplaceAllString(message, ""))
	}
	message = rowNumberPattern.ReplaceAllString(message, "at row N")
	message = duplicateEntryValue.ReplaceAllString(message, "${1}'***'")
	message = dsnCredentials.ReplaceAllString(message, "://***:***@")
	message = passwordParameter.ReplaceAllString(message, "${1}***")
	message = whitespacePattern.ReplaceAllString(message, " ")
	message = strings.TrimSpace(message)
	if message == "" {
		message = "未知错误"
	}
	return code, truncateRunes(message, 4000)
}

func truncateRunes(value string, max int) string {
	runes := []rune(value)
	if len(runes) <= max {
		return value
	}
	return string(runes[:max])
}
