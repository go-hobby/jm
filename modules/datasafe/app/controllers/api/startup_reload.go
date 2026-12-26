package api

import (
	"data-safe/app/global/consts"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"

	"github.com/gin-gonic/gin"
)

// ReloadProxyOnStartup regenerates Proxy rules from ss_config and restarts the
// local Proxy. It uses the same implementation as the manual "reload strategy"
// action, but does not broadcast to other DataSafe nodes.
func ReloadProxyOnStartup() error {
	recorder := httptest.NewRecorder()
	internalContext, _ := gin.CreateTestContext(recorder)
	internalContext.Request = httptest.NewRequest(http.MethodGet, "/admin/restart", nil)
	internalContext.Request.Header.Set("X-DATASAFE-LOCAL-ONLY", "1")

	(&Restart{}).Restart(internalContext)

	var result struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &result); err != nil {
		return fmt.Errorf("解析启动重载策略结果失败: %w", err)
	}
	if recorder.Code != http.StatusOK || result.Code != consts.CurdStatusOkCode {
		if result.Msg == "" {
			result.Msg = "启动重载策略失败"
		}
		return fmt.Errorf("%s", result.Msg)
	}
	return nil
}
