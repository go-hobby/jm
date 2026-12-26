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
	ProxyPort                int    `json:"proxy_port"`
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
	if params.ProxyPort != 0 && (params.ProxyPort < 1 || params.ProxyPort > 65535) {
		response.Fail(c, consts.ValidatorParamsCheckFailCode, "代理端口必须在 1 到 65535 之间", "")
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
	setting, err := model.LoadProxySetting()
	if err != nil {
		response.Fail(c, consts.ServerOccurredErrorCode, "读取运行设置失败", "")
		return
	}
	if params.ProxyPort != 0 {
		setting.ProxyPort = params.ProxyPort
	}
	setting.ProxyServerVersion = params.ProxyServerVersion
	setting.ProxyServerVersionSuffix = params.ProxyServerVersionSuffix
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
		ProxyPort:                setting.ProxyPort,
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
