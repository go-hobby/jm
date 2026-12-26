package api

import (
	"data-safe/app/global/consts"
	"data-safe/app/model"
	"data-safe/utils/response"
	"strings"

	"github.com/gin-gonic/gin"
)

type SQLAudit struct{}

func (*SQLAudit) List(c *gin.Context) {
	params := struct {
		Page             int    `form:"page"`
		Size             int    `form:"size"`
		Status           string `form:"status"`
		Search           string `form:"search"`
		Operation        string `form:"operation"`
		TransactionID    string `form:"transaction_id"`
		IncludeTechnical bool   `form:"include_technical"`
	}{}
	if err := c.ShouldBindQuery(&params); err != nil {
		response.Fail(c, consts.ValidatorParamsCheckFailCode, consts.ValidatorParamsCheckFailMsg, "")
		return
	}
	if params.Page < 1 {
		params.Page = 1
	}
	if params.Size < 1 {
		params.Size = 20
	}
	transactionID := strings.TrimSpace(params.TransactionID)
	if transactionID != "" {
		if len(transactionID) > 64 {
			response.Fail(c, consts.ValidatorParamsCheckFailCode, "事务批次标识过长", "")
			return
		}
		rows, err := model.SQLAuditRecord{}.ListTransaction(transactionID, 500)
		if err != nil {
			response.Fail(c, consts.ServerOccurredErrorCode, "读取事务批次失败："+err.Error(), "")
			return
		}
		response.Success(c, consts.CurdStatusOkMsg, map[string]any{
			"list": rows, "count": len(rows), "transaction_id": transactionID,
			"sql_content_encrypted": model.SQLAuditEncryptionEnabled(),
		})
		return
	}
	operation := strings.ToUpper(strings.TrimSpace(params.Operation))
	switch operation {
	case "", "QUERY", "INSERT", "UPDATE", "DELETE", "DDL", "CONTROL", "OTHER":
	default:
		response.Fail(c, consts.ValidatorParamsCheckFailCode, "不支持的操作类型筛选条件", "")
		return
	}
	rows, total, err := model.SQLAuditRecord{}.List(
		params.Page,
		params.Size,
		strings.ToLower(strings.TrimSpace(params.Status)),
		strings.TrimSpace(params.Search),
		operation,
		params.IncludeTechnical,
	)
	if err != nil {
		response.Fail(c, consts.ServerOccurredErrorCode, "读取 SQL 审计记录失败："+err.Error(), "")
		return
	}
	response.Success(c, consts.CurdStatusOkMsg, map[string]any{
		"list": rows, "count": total,
		"sql_content_encrypted": model.SQLAuditEncryptionEnabled(),
	})
}
