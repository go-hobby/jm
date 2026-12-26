package auditlog

import (
	"encoding/json"
	"testing"
)

func TestBuildStrategyAuditRow(t *testing.T) {
	entry := StrategyEntry{
		Timestamp: "2026-12-15T14:30:00Z",
		RequestID: "request-1",
		Operation: "add_strategy",
		Phase:     "after_change",
		Result:    "succeeded",
		Actor:     Actor{UserID: 1, RoleID: 2, IP: "127.0.0.1"},
		Strategies: []Strategy{{
			ID:           10,
			DataSourceID: 1,
			Table:        "users",
			Columns:      "email",
			AlgoID:       5,
		}},
		Algorithms: []Algorithm{{
			ID:    5,
			Value: "AES",
			Key:   "secret-key",
		}},
		DDL: []string{"ALTER TABLE `users` MODIFY COLUMN `email` VARCHAR(255) NULL"},
	}
	row, err := buildStrategyAuditRow(entry)
	if err != nil {
		t.Fatalf("buildStrategyAuditRow returned an error: %v", err)
	}
	if row.RequestID != entry.RequestID || row.ActorUserID != 1 || row.ActorRoleID != 2 {
		t.Fatalf("unexpected audit row: %+v", row)
	}
	var algorithms []Algorithm
	if err := json.Unmarshal([]byte(row.AlgorithmsJSON), &algorithms); err != nil {
		t.Fatalf("decode algorithms snapshot: %v", err)
	}
	if len(algorithms) != 1 || algorithms[0].Key != "secret-key" {
		t.Fatalf("algorithm snapshot was not preserved: %+v", algorithms)
	}
}
