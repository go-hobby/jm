package model

import (
	"errors"
	"strings"
	"time"

	"data-safe/app/global/variable"
	"gorm.io/gorm"
)

const (
	TLSCertificateSourceGenerated = "generated"
	TLSCertificateSourceUploaded  = "uploaded"
	TLSCertificateSourcePath      = "path"
	DefaultTLSMinVersion          = "TLSv1.2"
)

type CnfTLSCertificateModel struct {
	ID          int64  `json:"id" gorm:"column:id;primaryKey;autoIncrement"`
	Name        string `json:"name" gorm:"column:name;size:128;not null;uniqueIndex"`
	Source      string `json:"source" gorm:"column:source;size:16;not null;default:'generated'"`
	CertPath    string `json:"cert_path" gorm:"column:cert_path;size:512;not null;default:''"`
	KeyPath     string `json:"key_path" gorm:"column:key_path;size:512;not null;default:''"`
	CAPath      string `json:"ca_path" gorm:"column:ca_path;size:512;not null;default:''"`
	Subject     string `json:"subject" gorm:"column:subject;size:255;not null;default:''"`
	Issuer      string `json:"issuer" gorm:"column:issuer;size:255;not null;default:''"`
	SANs        string `json:"sans" gorm:"column:sans;size:1024;not null;default:''"`
	Fingerprint string `json:"fingerprint" gorm:"column:fingerprint;size:128;not null;default:''"`
	NotBefore   int64  `json:"not_before" gorm:"column:not_before;not null;default:0"`
	NotAfter    int64  `json:"not_after" gorm:"column:not_after;not null;default:0"`
	CreatedAt   int64  `json:"created_at" gorm:"column:created_at;not null;default:0"`
	UpdatedAt   int64  `json:"updated_at" gorm:"column:updated_at;not null;default:0"`
}

func (*CnfTLSCertificateModel) TableName() string { return "cnf_tls_certificate" }

type CnfTLSSettingModel struct {
	ID                     int64  `json:"id" gorm:"column:id;primaryKey"`
	FrontendConfigured     int8   `json:"frontend_configured" gorm:"column:frontend_configured;not null;default:1"`
	FrontendCertificateID  int64  `json:"frontend_certificate_id" gorm:"column:frontend_certificate_id;not null;default:0"`
	FrontendAllowPlaintext int8   `json:"frontend_allow_plaintext" gorm:"column:frontend_allow_plaintext;not null;default:0"`
	FrontendMinVersion     string `json:"frontend_min_version" gorm:"column:frontend_min_version;size:16;not null;default:'TLSv1.2'"`
	UpdatedAt              int64  `json:"updated_at" gorm:"column:updated_at;not null;default:0"`
}

func (*CnfTLSSettingModel) TableName() string { return "cnf_tls_setting" }

func DefaultTLSSetting() CnfTLSSettingModel {
	return CnfTLSSettingModel{
		ID:                 1,
		FrontendConfigured: 1,
		FrontendMinVersion: DefaultTLSMinVersion,
	}
}

func NormalizeTLSVersion(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "", "default", "tlsv1.2", "tls1.2", "1.2":
		return "TLSv1.2"
	case "tlsv1.3", "tls1.3", "1.3":
		return "TLSv1.3"
	default:
		return DefaultTLSMinVersion
	}
}

func LoadTLSSetting() (CnfTLSSettingModel, error) {
	result := DefaultTLSSetting()
	var stored CnfTLSSettingModel
	err := variable.GormDb.Where("id = ?", 1).First(&stored).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return result, nil
	}
	if err != nil {
		return result, err
	}
	// 3307 TLS is always managed by the page. Keep the legacy column at 1 so
	// upgraded installations never fall back to process-level certificate paths.
	stored.FrontendConfigured = 1
	if stored.FrontendAllowPlaintext != 0 {
		stored.FrontendAllowPlaintext = 1
	}
	stored.FrontendMinVersion = NormalizeTLSVersion(stored.FrontendMinVersion)
	return stored, nil
}

func SaveTLSSetting(setting CnfTLSSettingModel) error {
	setting.ID = 1
	setting.FrontendConfigured = 1
	if setting.FrontendAllowPlaintext != 0 {
		setting.FrontendAllowPlaintext = 1
	}
	setting.FrontendMinVersion = NormalizeTLSVersion(setting.FrontendMinVersion)
	if setting.FrontendCertificateID > 0 {
		cert, err := FindTLSCertificate(setting.FrontendCertificateID)
		if err != nil {
			return errors.New("前端 TLS 证书不存在")
		}
		if cert.NotAfter > 0 && time.Now().Unix() > cert.NotAfter {
			return errors.New("前端 TLS 证书已过期")
		}
	}
	if setting.FrontendCertificateID == 0 {
		setting.FrontendAllowPlaintext = 1
	}
	setting.UpdatedAt = time.Now().Unix()
	var existing CnfTLSSettingModel
	err := variable.GormDb.Where("id = ?", 1).First(&existing).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return variable.GormDb.Create(&setting).Error
	}
	if err != nil {
		return err
	}
	return variable.GormDb.Save(&setting).Error
}

func ListTLSCertificates() ([]CnfTLSCertificateModel, error) {
	var list []CnfTLSCertificateModel
	err := variable.GormDb.Order("id desc").Find(&list).Error
	return list, err
}

func FindTLSCertificate(id int64) (CnfTLSCertificateModel, error) {
	var cert CnfTLSCertificateModel
	err := variable.GormDb.Where("id = ?", id).First(&cert).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return cert, errors.New("证书不存在")
	}
	return cert, err
}

func FindTLSCertificateByName(name string) (CnfTLSCertificateModel, error) {
	var cert CnfTLSCertificateModel
	err := variable.GormDb.Where("name = ?", strings.TrimSpace(name)).First(&cert).Error
	return cert, err
}

func AddTLSCertificate(cert *CnfTLSCertificateModel) error {
	now := time.Now().Unix()
	cert.CreatedAt = now
	cert.UpdatedAt = now
	return variable.GormDb.Create(cert).Error
}

func DeleteTLSCertificate(id int64) error {
	result := variable.GormDb.Where("id = ?", id).Delete(&CnfTLSCertificateModel{})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return errors.New("证书不存在")
	}
	return nil
}

func TLSCertificateInUse(id int64) (bool, error) {
	var count int64
	if err := variable.GormDb.Model(&CnfDataSourceModel{}).
		Where("tls_certificate_id = ?", id).Count(&count).Error; err != nil {
		return false, err
	}
	return count > 0, nil
}
