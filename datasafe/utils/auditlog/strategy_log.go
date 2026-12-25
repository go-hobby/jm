package auditlog

import (
	"encoding/json"
	"time"

	"data-safe/app/global/variable"
)

type Actor struct {
	UserID int64  `json:"user_id"`
	RoleID int64  `json:"role_id"`
	IP     string `json:"ip"`
}

type Strategy struct {
	ID           int64  `json:"id"`
	DataSourceID int64  `json:"data_source_id"`
	Table        string `json:"table"`
	Columns      string `json:"columns"`
	AlgoID       int64  `json:"algo_id"`
	CreatedAt    int64  `json:"created_at"`
	UpdatedAt    int64  `json:"updated_at"`
	Type         string `json:"type"`
	Number       int    `json:"number"`
	Status       int8   `json:"status"`
	DataCount    int64  `json:"data_count"`
	M            int64  `json:"m"`
	N            int64  `json:"n"`
	ReplaceChar  string `json:"replace_char"`
	SpecialChar  string `json:"special_char"`
	AlgoType     int8   `json:"algo_type"`
}

type Algorithm struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	Value     string `json:"value"`
	Key       string `json:"key"`
	Type      int8   `json:"type"`
	Desc      string `json:"desc"`
	IsSupport int8   `json:"is_support"`
	Default   int    `json:"default"`
	Achieve   int8   `json:"achieve"`
}

type StrategyEntry struct {
	Timestamp  string      `json:"timestamp"`
	RequestID  string      `json:"request_id"`
	Operation  string      `json:"operation"`
	Phase      string      `json:"phase"`
	Result     string      `json:"result"`
	Error      string      `json:"error,omitempty"`
	Actor      Actor       `json:"actor"`
	Strategies []Strategy  `json:"strategies"`
	Algorithms []Algorithm `json:"algorithms"`
	DDL        []string    `json:"ddl,omitempty"`
}

type strategyAuditRow struct {
	ID             int64     `gorm:"column:id"`
	RequestID      string    `gorm:"column:request_id"`
	Operation      string    `gorm:"column:operation"`
	Phase          string    `gorm:"column:phase"`
	Result         string    `gorm:"column:result"`
	ErrorMessage   string    `gorm:"column:error_message"`
	ActorUserID    int64     `gorm:"column:actor_user_id"`
	ActorRoleID    int64     `gorm:"column:actor_role_id"`
	ActorIP        string    `gorm:"column:actor_ip"`
	StrategiesJSON string    `gorm:"column:strategies_json"`
	AlgorithmsJSON string    `gorm:"column:algorithms_json"`
	DDLJSON        string    `gorm:"column:ddl_json"`
	CreatedAt      time.Time `gorm:"column:created_at"`
}

func (*strategyAuditRow) TableName() string {
	return "cnf_strategy_audit_log"
}

func WriteStrategy(entry StrategyEntry) error {
	row, err := buildStrategyAuditRow(entry)
	if err != nil {
		return err
	}
	return variable.GormDb.Create(row).Error
}

func buildStrategyAuditRow(entry StrategyEntry) (*strategyAuditRow, error) {
	if entry.Timestamp == "" {
		entry.Timestamp = time.Now().Format(time.RFC3339Nano)
	}
	strategies, err := json.Marshal(entry.Strategies)
	if err != nil {
		return nil, err
	}
	algorithms, err := json.Marshal(entry.Algorithms)
	if err != nil {
		return nil, err
	}
	ddl, err := json.Marshal(entry.DDL)
	if err != nil {
		return nil, err
	}
	createdAt, err := time.Parse(time.RFC3339Nano, entry.Timestamp)
	if err != nil {
		createdAt = time.Now()
	}
	return &strategyAuditRow{
		RequestID:      entry.RequestID,
		Operation:      entry.Operation,
		Phase:          entry.Phase,
		Result:         entry.Result,
		ErrorMessage:   entry.Error,
		ActorUserID:    entry.Actor.UserID,
		ActorRoleID:    entry.Actor.RoleID,
		ActorIP:        entry.Actor.IP,
		StrategiesJSON: string(strategies),
		AlgorithmsJSON: string(algorithms),
		DDLJSON:        string(ddl),
		CreatedAt:      createdAt,
	}, nil
}
