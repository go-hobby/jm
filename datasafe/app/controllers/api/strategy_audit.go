package api

import (
	"fmt"
	"strconv"
	"sync/atomic"
	"time"

	"data-safe/app/model"
	"data-safe/utils/auditlog"

	"github.com/gin-gonic/gin"
)

var strategyAuditSequence uint64

func strategyAuditRequestID(c *gin.Context) string {
	if requestID := c.GetHeader("X-Request-ID"); requestID != "" {
		return requestID
	}
	sequence := atomic.AddUint64(&strategyAuditSequence, 1)
	return fmt.Sprintf("%d-%d", time.Now().UnixNano(), sequence)
}

func strategyAuditActor(c *gin.Context) auditlog.Actor {
	return auditlog.Actor{
		UserID: contextInt64(c, "userId"),
		RoleID: contextInt64(c, "roleId"),
		IP:     c.ClientIP(),
	}
}

func contextInt64(c *gin.Context, key string) int64 {
	value, exists := c.Get(key)
	if !exists {
		return 0
	}
	switch typed := value.(type) {
	case int64:
		return typed
	case int:
		return int64(typed)
	case uint:
		return int64(typed)
	case float64:
		return int64(typed)
	case string:
		parsed, _ := strconv.ParseInt(typed, 10, 64)
		return parsed
	default:
		return 0
	}
}

func strategySnapshots(strategies []*model.CnfStrategyModel) []auditlog.Strategy {
	result := make([]auditlog.Strategy, 0, len(strategies))
	for _, strategy := range strategies {
		if strategy == nil {
			continue
		}
		result = append(result, auditlog.Strategy{
			ID:           strategy.ID,
			DataSourceID: strategy.DataSourceId,
			Table:        strategy.Table,
			Columns:      strategy.Columns,
			AlgoID:       strategy.AlgoId,
			CreatedAt:    strategy.CreatedAt,
			UpdatedAt:    strategy.UpdatedAt,
			Type:         strategy.Type,
			Number:       strategy.Number,
			Status:       strategy.Status,
			DataCount:    strategy.DataCount,
			M:            strategy.M,
			N:            strategy.N,
			ReplaceChar:  strategy.ReplaceChar,
			SpecialChar:  strategy.SpecialChar,
			AlgoType:     strategy.AlgoType,
		})
	}
	return result
}

func strategyAlgorithmSnapshots(strategies []*model.CnfStrategyModel) ([]auditlog.Algorithm, error) {
	seen := make(map[int64]bool)
	result := make([]auditlog.Algorithm, 0)
	for _, strategy := range strategies {
		if strategy == nil || seen[strategy.AlgoId] {
			continue
		}
		seen[strategy.AlgoId] = true
		algorithm := model.CnfAlgoModel{}
		algorithm.FindOne(map[string]any{"id": strategy.AlgoId})
		if algorithm.ID == 0 {
			return nil, fmt.Errorf("审计日志无法获取算法%d", strategy.AlgoId)
		}
		result = append(result, auditlog.Algorithm{
			ID:        algorithm.ID,
			Name:      algorithm.Name,
			Value:     algorithm.Value,
			Key:       algorithm.Keys,
			Type:      algorithm.Type,
			Desc:      algorithm.Desc,
			IsSupport: algorithm.IsSupport,
			Default:   algorithm.Default,
			Achieve:   algorithm.Achieve,
		})
	}
	return result, nil
}

func writeStrategyAudit(
	c *gin.Context,
	requestID, operation, phase, result, operationError string,
	strategies []*model.CnfStrategyModel,
	ddl []string,
) error {
	algorithms, err := strategyAlgorithmSnapshots(strategies)
	if err != nil {
		return err
	}
	return auditlog.WriteStrategy(auditlog.StrategyEntry{
		RequestID:  requestID,
		Operation:  operation,
		Phase:      phase,
		Result:     result,
		Error:      operationError,
		Actor:      strategyAuditActor(c),
		Strategies: strategySnapshots(strategies),
		Algorithms: algorithms,
		DDL:        ddl,
	})
}
