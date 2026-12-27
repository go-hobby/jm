package host

import (
	"fmt"

	"data-safe/app/global/variable"
	"data-safe/app/model"
	"data-safe/app/tlsmanager"
)

// TLSRuntimeSettings is the runtime TLS configuration resolved from the page
// settings. Managed=false means the legacy environment/CLI settings remain in
// effect.
type TLSRuntimeSettings struct {
	FrontendManaged        bool
	FrontendCert           string
	FrontendKey            string
	FrontendAllowPlaintext bool
	FrontendMinVersion     string
}

func LoadTLSRuntimeSettings() (TLSRuntimeSettings, error) {
	if variable.GormDb == nil {
		return TLSRuntimeSettings{FrontendMinVersion: model.DefaultTLSMinVersion}, nil
	}
	setting, err := model.LoadTLSSetting()
	if err != nil {
		return TLSRuntimeSettings{}, fmt.Errorf("load TLS settings: %w", err)
	}
	result := TLSRuntimeSettings{
		FrontendMinVersion: setting.FrontendMinVersion,
	}
	if setting.FrontendConfigured != 0 {
		result.FrontendManaged = true
		if setting.FrontendCertificateID > 0 {
			cert, err := model.FindTLSCertificate(setting.FrontendCertificateID)
			if err != nil {
				return TLSRuntimeSettings{}, fmt.Errorf("load frontend TLS certificate: %w", err)
			}
			info, err := tlsmanager.ValidateFiles(cert.CertPath, cert.KeyPath, cert.CAPath)
			if err != nil {
				return TLSRuntimeSettings{}, fmt.Errorf("validate frontend TLS certificate %q: %w", cert.Name, err)
			}
			if tlsmanager.IsExpired(info) {
				return TLSRuntimeSettings{}, fmt.Errorf("frontend TLS certificate %q is expired", cert.Name)
			}
			result.FrontendCert = cert.CertPath
			result.FrontendKey = cert.KeyPath
			result.FrontendAllowPlaintext = setting.FrontendAllowPlaintext != 0
		} else {
			result.FrontendAllowPlaintext = true
		}
	}
	return result, nil
}
