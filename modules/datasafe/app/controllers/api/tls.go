package api

import (
	"data-safe/app/global/consts"
	"data-safe/app/model"
	"data-safe/app/tlsmanager"
	"data-safe/utils/response"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

const maxTLSFileBytes = 128 << 10

type TLS struct{}

type tlsSettingRequest struct {
	FrontendCertificateID  int64  `json:"frontend_certificate_id"`
	FrontendAllowPlaintext bool   `json:"frontend_allow_plaintext"`
	FrontendMinVersion     string `json:"frontend_min_version"`
}

func (*TLS) Overview(c *gin.Context) {
	certificates, err := model.ListTLSCertificates()
	if err != nil {
		response.Fail(c, consts.ServerOccurredErrorCode, "读取证书列表失败："+err.Error(), "")
		return
	}
	setting, err := model.LoadTLSSetting()
	if err != nil {
		response.Fail(c, consts.ServerOccurredErrorCode, "读取 TLS 配置失败："+err.Error(), "")
		return
	}
	now := time.Now().Unix()
	list := make([]gin.H, 0, len(certificates))
	for _, cert := range certificates {
		list = append(list, gin.H{
			"id": cert.ID, "name": cert.Name, "source": cert.Source,
			"cert_path": cert.CertPath, "ca_path": cert.CAPath,
			"subject": cert.Subject, "issuer": cert.Issuer, "sans": cert.SANs,
			"fingerprint": cert.Fingerprint, "not_before": cert.NotBefore, "not_after": cert.NotAfter,
			"created_at": cert.CreatedAt, "expired": cert.NotAfter > 0 && cert.NotAfter < now,
			"active_frontend": setting.FrontendCertificateID == cert.ID, "ca_only": cert.KeyPath == "",
		})
	}
	response.Success(c, consts.CurdStatusOkMsg, gin.H{
		"list": list,
		"settings": gin.H{
			"frontend_certificate_id":  setting.FrontendCertificateID,
			"frontend_allow_plaintext": setting.FrontendAllowPlaintext != 0,
			"frontend_min_version":     setting.FrontendMinVersion,
		},
	})
}

func (*TLS) CreateCertificate(c *gin.Context) {
	type payload struct {
		Action     string   `json:"action"`
		Name       string   `json:"name"`
		CommonName string   `json:"common_name"`
		SANs       []string `json:"sans"`
		Days       int      `json:"days"`
		CertPEM    string   `json:"cert_pem"`
		KeyPEM     string   `json:"key_pem"`
		CAPEM      string   `json:"ca_pem"`
		CertPath   string   `json:"cert_path"`
		KeyPath    string   `json:"key_path"`
		CAPath     string   `json:"ca_path"`
	}
	var req payload
	if c.ShouldBindJSON(&req) != nil {
		response.Fail(c, consts.ValidatorParamsCheckFailCode, consts.ValidatorParamsCheckFailMsg, "")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" {
		response.Fail(c, consts.ValidatorParamsCheckFailCode, "请输入证书名称", "")
		return
	}
	if existing, _ := model.FindTLSCertificateByName(req.Name); existing.ID != 0 {
		response.Fail(c, consts.ServerOccurredErrorCode, "证书名称已存在", "")
		return
	}
	var generated tlsmanager.Generated
	var err error
	source := ""
	switch strings.ToLower(strings.TrimSpace(req.Action)) {
	case "generate":
		source = model.TLSCertificateSourceGenerated
		generated, err = tlsmanager.Generate(req.Name, req.CommonName, req.SANs, req.Days)
	case "upload":
		source = model.TLSCertificateSourceUploaded
		if len(req.CertPEM) > maxTLSFileBytes*4 || len(req.KeyPEM) > maxTLSFileBytes*4 || len(req.CAPEM) > maxTLSFileBytes*4 {
			response.Fail(c, consts.ValidatorParamsCheckFailCode, "证书内容过大", "")
			return
		}
		if strings.TrimSpace(req.CertPEM) == "" || strings.TrimSpace(req.KeyPEM) == "" {
			response.Fail(c, consts.ValidatorParamsCheckFailCode, "请上传证书和私钥", "")
			return
		}
		generated, err = tlsmanager.SavePEM(req.Name, []byte(req.CertPEM), []byte(req.KeyPEM), []byte(req.CAPEM))
	case "path":
		source = model.TLSCertificateSourcePath
		certPath := strings.TrimSpace(req.CertPath)
		keyPath := strings.TrimSpace(req.KeyPath)
		caPath := strings.TrimSpace(req.CAPath)
		if !filepath.IsAbs(certPath) || !filepath.IsAbs(keyPath) || (caPath != "" && !filepath.IsAbs(caPath)) {
			response.Fail(c, consts.ValidatorParamsCheckFailCode, "证书路径必须使用绝对路径", "")
			return
		}
		info, validateErr := tlsmanager.ValidateFiles(certPath, keyPath, caPath)
		if validateErr != nil {
			response.Fail(c, consts.ServerOccurredErrorCode, "证书文件校验失败："+validateErr.Error(), "")
			return
		}
		generated = tlsmanager.Generated{CertPath: certPath, KeyPath: keyPath, CAPath: caPath, Info: info}
	case "ca":
		caPEM := strings.TrimSpace(req.CAPEM)
		caPath := strings.TrimSpace(req.CAPath)
		if caPEM != "" {
			source = model.TLSCertificateSourceUploaded
			generated, err = tlsmanager.SaveCA(req.Name, []byte(caPEM))
		} else {
			source = model.TLSCertificateSourcePath
			if caPath == "" || !filepath.IsAbs(caPath) {
				response.Fail(c, consts.ValidatorParamsCheckFailCode, "CA 证书路径必须使用绝对路径", "")
				return
			}
			info, validateErr := tlsmanager.ValidateCAFile(caPath)
			if validateErr != nil {
				response.Fail(c, consts.ServerOccurredErrorCode, "CA 证书校验失败："+validateErr.Error(), "")
				return
			}
			generated = tlsmanager.Generated{CertPath: caPath, CAPath: caPath, Info: info}
		}
	default:
		response.Fail(c, consts.ValidatorParamsCheckFailCode, "不支持的证书操作", "")
		return
	}
	if err != nil {
		response.Fail(c, consts.ServerOccurredErrorCode, "证书处理失败："+err.Error(), "")
		return
	}
	cert := model.CnfTLSCertificateModel{
		Name: req.Name, Source: source,
		CertPath: generated.CertPath, KeyPath: generated.KeyPath, CAPath: generated.CAPath,
		Subject: generated.Info.Subject, Issuer: generated.Info.Issuer, SANs: generated.Info.SANs,
		Fingerprint: generated.Info.Fingerprint,
		NotBefore:   generated.Info.NotBefore, NotAfter: generated.Info.NotAfter,
	}
	if err := model.AddTLSCertificate(&cert); err != nil {
		_ = tlsmanager.RemoveManaged(generated.CertPath, generated.KeyPath, generated.CAPath)
		response.Fail(c, consts.ServerOccurredErrorCode, "保存证书失败："+err.Error(), "")
		return
	}
	response.Success(c, consts.CurdStatusOkMsg, gin.H{
		"id": cert.ID, "name": cert.Name, "source": cert.Source,
		"subject": cert.Subject, "issuer": cert.Issuer, "sans": cert.SANs,
		"fingerprint": cert.Fingerprint, "not_before": cert.NotBefore, "not_after": cert.NotAfter,
	})
}

func (*TLS) SaveSettings(c *gin.Context) {
	var req tlsSettingRequest
	if c.ShouldBindJSON(&req) != nil {
		response.Fail(c, consts.ValidatorParamsCheckFailCode, consts.ValidatorParamsCheckFailMsg, "")
		return
	}
	if req.FrontendCertificateID > 0 {
		cert, err := model.FindTLSCertificate(req.FrontendCertificateID)
		if err != nil {
			response.Fail(c, consts.ValidatorParamsCheckFailCode, "前端 TLS 证书不存在", "")
			return
		}
		if strings.TrimSpace(cert.KeyPath) == "" {
			response.Fail(c, consts.ValidatorParamsCheckFailCode, "CA 证书没有私钥，不能用于 MySQL 代理 TLS", "")
			return
		}
	}
	setting := model.CnfTLSSettingModel{
		FrontendConfigured:     1,
		FrontendCertificateID:  req.FrontendCertificateID,
		FrontendAllowPlaintext: boolToInt8(req.FrontendAllowPlaintext),
		FrontendMinVersion:     model.NormalizeTLSVersion(req.FrontendMinVersion),
	}
	if err := model.SaveTLSSetting(setting); err != nil {
		response.Fail(c, consts.ServerOccurredErrorCode, err.Error(), "")
		return
	}
	response.Success(c, consts.CurdStatusOkMsg, gin.H{
		"message": "TLS 配置已保存，请重启服务进程后生效",
	})
}

func (*TLS) DeleteCertificate(c *gin.Context) {
	var req struct {
		ID int64 `form:"id"`
	}
	if c.ShouldBindQuery(&req) != nil || req.ID <= 0 {
		response.Fail(c, consts.ValidatorParamsCheckFailCode, consts.ValidatorParamsCheckFailMsg, "")
		return
	}
	cert, err := model.FindTLSCertificate(req.ID)
	if err != nil {
		response.Fail(c, consts.ServerOccurredErrorCode, err.Error(), "")
		return
	}
	setting, err := model.LoadTLSSetting()
	if err != nil {
		response.Fail(c, consts.ServerOccurredErrorCode, "读取 TLS 配置失败："+err.Error(), "")
		return
	}
	if setting.FrontendCertificateID == cert.ID {
		response.Fail(c, consts.ServerOccurredErrorCode, "该证书正在用于 MySQL 代理 TLS，请先切换证书", "")
		return
	}
	if inUse, err := model.TLSCertificateInUse(cert.ID); err != nil {
		response.Fail(c, consts.ServerOccurredErrorCode, "读取数据源证书引用失败："+err.Error(), "")
		return
	} else if inUse {
		response.Fail(c, consts.ServerOccurredErrorCode, "该证书正在用于数据库 TLS，请先切换数据源证书", "")
		return
	}
	if err := model.DeleteTLSCertificate(cert.ID); err != nil {
		response.Fail(c, consts.ServerOccurredErrorCode, "删除证书失败："+err.Error(), "")
		return
	}
	if cert.Source != model.TLSCertificateSourcePath {
		_ = tlsmanager.RemoveManaged(cert.CertPath, cert.KeyPath, cert.CAPath)
	}
	response.Success(c, consts.CurdStatusOkMsg, nil)
}

func (*TLS) CertificateDetail(c *gin.Context) {
	var req struct {
		ID int64 `form:"id"`
	}
	if c.ShouldBindQuery(&req) != nil || req.ID <= 0 {
		response.Fail(c, consts.ValidatorParamsCheckFailCode, consts.ValidatorParamsCheckFailMsg, "")
		return
	}
	cert, err := model.FindTLSCertificate(req.ID)
	if err != nil {
		response.Fail(c, consts.ServerOccurredErrorCode, err.Error(), "")
		return
	}
	certPEM, err := os.ReadFile(cert.CertPath)
	if err != nil {
		response.Fail(c, consts.ServerOccurredErrorCode, "读取证书文件失败："+err.Error(), "")
		return
	}
	caPEM := []byte(nil)
	if strings.TrimSpace(cert.CAPath) != "" {
		caPEM, _ = os.ReadFile(cert.CAPath)
	}
	response.Success(c, consts.CurdStatusOkMsg, gin.H{
		"id": cert.ID, "name": cert.Name, "source": cert.Source,
		"cert_path": cert.CertPath, "ca_path": cert.CAPath,
		"cert_pem": string(certPEM), "ca_pem": string(caPEM),
		"subject": cert.Subject, "issuer": cert.Issuer, "sans": cert.SANs,
		"fingerprint": cert.Fingerprint, "not_before": cert.NotBefore, "not_after": cert.NotAfter,
	})
}

func boolToInt8(value bool) int8 {
	if value {
		return 1
	}
	return 0
}
