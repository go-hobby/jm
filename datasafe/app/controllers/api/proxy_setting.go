package api

import (
	"data-safe/app/global/consts"
	"data-safe/app/model"
	"data-safe/utils/response"
	"strings"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
)

type ProxySetting struct{}

type proxySettingPayload struct {
	SQLShow                  bool   `json:"sql_show"`
	SystemLogLevel           string `json:"system_log_level"`
	CommandExecutorSize      int    `json:"command_executor_size"`
	ProxyServerVersion       string `json:"proxy_server_version"`
	ProxyServerVersionSuffix string `json:"proxy_server_version_suffix"`
}

func (*ProxySetting) Get(c *gin.Context) {
	setting, err := model.LoadProxySetting()
	if err != nil {
		response.Fail(c, consts.ServerOccurredErrorCode, "查询运行设置失败", "")
		return
	}
	response.Success(c, consts.CurdStatusOkMsg, proxySettingResponse(setting))
}

func (*ProxySetting) Save(c *gin.Context) {
	params := proxySettingPayload{}
	if err := c.ShouldBindJSON(&params); err != nil {
		response.Fail(c, consts.ValidatorParamsCheckFailCode, "参数格式错误", "")
		return
	}
	params.SystemLogLevel = strings.ToUpper(strings.TrimSpace(params.SystemLogLevel))
	if !isValidProxyLogLevel(params.SystemLogLevel) {
		response.Fail(c, consts.ValidatorParamsCheckFailCode, "系统日志级别仅支持 ERROR、WARN、INFO、DEBUG", "")
		return
	}
	if params.CommandExecutorSize < 0 || params.CommandExecutorSize > model.MaxProxyCommandExecutorSize {
		response.Fail(c, consts.ValidatorParamsCheckFailCode, "命令线程数必须在 0 到 2048 之间", "")
		return
	}
	params.ProxyServerVersion = strings.TrimSpace(params.ProxyServerVersion)
	if !isValidProxyServerVersion(params.ProxyServerVersion) {
		response.Fail(c, consts.ValidatorParamsCheckFailCode, "服务器版本文案仅支持不超过64个可见 ASCII 字符", "")
		return
	}
	params.ProxyServerVersion = model.NormalizeProxyServerVersion(params.ProxyServerVersion)
	params.ProxyServerVersionSuffix = strings.TrimSpace(params.ProxyServerVersionSuffix)
	if !isValidProxyServerVersionSuffix(params.ProxyServerVersionSuffix) {
		response.Fail(c, consts.ValidatorParamsCheckFailCode, "Proxy 版本显示文案仅支持不超过128个可见 ASCII 字符", "")
		return
	}
	params.ProxyServerVersionSuffix = model.NormalizeProxyServerVersionSuffix(params.ProxyServerVersionSuffix)
	setting := model.CnfProxySettingModel{
		SQLShow:                  boolToInt8(params.SQLShow),
		SystemLogLevel:           params.SystemLogLevel,
		CommandExecutorSize:      params.CommandExecutorSize,
		ProxyServerVersion:       params.ProxyServerVersion,
		ProxyServerVersionSuffix: params.ProxyServerVersionSuffix,
	}
	if err := model.SaveProxySetting(setting); err != nil {
		response.Fail(c, consts.ServerOccurredErrorCode, "保存运行设置失败", "")
		return
	}
	saved, err := model.LoadProxySetting()
	if err != nil {
		response.Fail(c, consts.ServerOccurredErrorCode, "重新读取运行设置失败", "")
		return
	}
	response.Success(c, consts.CurdStatusOkMsg, proxySettingResponse(saved))
}

func proxySettingResponse(setting model.CnfProxySettingModel) proxySettingPayload {
	return proxySettingPayload{
		SQLShow:                  setting.SQLShow == 1,
		SystemLogLevel:           setting.SystemLogLevel,
		CommandExecutorSize:      setting.CommandExecutorSize,
		ProxyServerVersion:       setting.ProxyServerVersion,
		ProxyServerVersionSuffix: setting.ProxyServerVersionSuffix,
	}
}

func isValidProxyServerVersion(value string) bool {
	if utf8.RuneCountInString(value) > model.MaxProxyServerVersionLength {
		return false
	}
	for _, each := range value {
		if each < 0x20 || each > 0x7E {
			return false
		}
	}
	return true
}

func isValidProxyServerVersionSuffix(value string) bool {
	if utf8.RuneCountInString(value) > model.MaxProxyServerVersionSuffixLength {
		return false
	}
	for _, each := range value {
		if each < 0x20 || each > 0x7E {
			return false
		}
	}
	return true
}

func isValidProxyLogLevel(value string) bool {
	switch value {
	case model.ProxyLogLevelError, model.ProxyLogLevelWarn, model.ProxyLogLevelInfo, model.ProxyLogLevelDebug:
		return true
	default:
		return false
	}
}

func boolToInt8(value bool) int8 {
	if value {
		return 1
	}
	return 0
}
