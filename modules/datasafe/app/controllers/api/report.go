package api

import (
	"bufio"
	"data-safe/app/global/consts"
	"data-safe/app/model"
	"data-safe/utils/response"
	"github.com/gin-gonic/gin"
	"net/url"
	"strconv"
	"strings"
)

// ReportSignKey is also used by the unified jm process for its internal
// DataSafe statistics report. It authenticates the legacy report protocol;
// management APIs continue to use their separate JWT authentication.
const ReportSignKey = "EEkCdT2n6ERRHVzj0Pt8ToPRmPOh9n0hJpqJhTUjur1ptqJbInzMY8qYpF6jOsaF"

const signKey = ReportSignKey

type Report struct {
}

func (*Report) Report(c *gin.Context) {
	if strings.HasPrefix(strings.ToLower(c.GetHeader("Content-Type")), "application/x-ndjson") {
		reportBatch(c)
		return
	}
	if !isValidReportSignKey(c.PostForm("signKey")) {
		response.Fail(c, consts.ServerOccurredErrorCode, "signKey错误", "")
		return
	}
	report := newReport(c.PostForm)
	if err := report.Add(); err != nil {
		response.Fail(c, consts.ServerOccurredErrorCode, "记录加密统计失败："+err.Error(), "")
		return
	}
	response.Success(c, consts.CurdStatusOkMsg, nil)
}

func reportBatch(c *gin.Context) {
	scanner := bufio.NewScanner(c.Request.Body)
	scanner.Buffer(make([]byte, 0, 4096), 1024*1024)
	reports := make([]model.Report, 0, 100)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		values, err := url.ParseQuery(line)
		if err != nil {
			response.Fail(c, consts.ServerOccurredErrorCode, "解析批量上报失败", "")
			return
		}
		if !isValidReportSignKey(values.Get("signKey")) {
			response.Fail(c, consts.ServerOccurredErrorCode, "signKey错误", "")
			return
		}
		reports = append(reports, newReport(values.Get))
	}
	if err := scanner.Err(); err != nil {
		response.Fail(c, consts.ServerOccurredErrorCode, "读取批量上报失败", "")
		return
	}
	if len(reports) == 0 {
		response.Success(c, consts.CurdStatusOkMsg, nil)
		return
	}
	if err := model.AddReports(reports); err != nil {
		response.Fail(c, consts.ServerOccurredErrorCode, "记录加密统计失败："+err.Error(), "")
		return
	}
	response.Success(c, consts.CurdStatusOkMsg, nil)
}

func newReport(get func(string) string) model.Report {
	return model.Report{
		Typ:             get("type"),
		DatabaseName:    get("databaseName"),
		SchemaName:      get("schemaName"),
		TableName:       get("tableName"),
		LogicColumnName: get("logicColumnName"),
		ID:              get("id"),
		Count:           parseReportCount(get("count")),
	}
}

func parseReportCount(value string) int64 {
	count, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
	if err != nil || count < 1 {
		return 1
	}
	return count
}

func isValidReportSignKey(value string) bool {
	return ReportSignKey == value
}
