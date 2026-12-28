package model

import (
	"data-safe/app/global/variable"
	"fmt"
	"gorm.io/gorm"
)

// CnfDataSourceModel 数据源表
type CnfDataSourceModel struct {
	ID               int64  `json:"id" gorm:"id"`     // ID
	Name             string `json:"name" gorm:"name"` // 数据源名称
	Type             string `json:"type" gorm:"type"` // 类型
	Ip               string `json:"ip" gorm:"ip"`     // 数据源IP
	Username         string `json:"username" gorm:"username"`
	Password         string `json:"password" gorm:"password"`
	Port             int64  `json:"port" gorm:"port"`                             // 数据源端口
	CreatedAt        int64  `json:"created_at" gorm:"created_at"`                 // 创建时间
	UpdatedAt        int64  `json:"updated_at" gorm:"updated_at"`                 // 更新时间
	Dbname           string `json:"dbname" gorm:"dbname"`                         // 数据库名称
	Schema           string `json:"schema" gorm:"schema"`                         // Schema
	CaPath           string `json:"ca_path" gorm:"ca_path"`                       // CA 证书路径
	TruststorePath   string `json:"truststore_path" gorm:"truststore_path"`       // ShardingSphere truststore路径
	MysqlTLSVersion  string `json:"mysql_tls_version" gorm:"mysql_tls_version"`   // MySQL TLS版本
	PostgresSSLMode  string `json:"postgres_ssl_mode" gorm:"postgres_ssl_mode"`   // PostgreSQL sslmode
	TLSCertificateID int64  `json:"tls_certificate_id" gorm:"tls_certificate_id"` // 关联的TLS证书ID
	Address          string `json:"address" gorm:"-"`                             // Schema
}

// TableName 表名称
func (*CnfDataSourceModel) TableName() string {
	return "cnf_data_source"
}

func (c *CnfDataSourceModel) GetCount() (count int64) {
	variable.GormDb.Model(c).Count(&count)
	return
}

func (c *CnfDataSourceModel) ALL() (data []*CnfDataSourceModel) {
	data, _ = c.ALLWithError()
	return
}

func (c *CnfDataSourceModel) ALLWithError() (data []*CnfDataSourceModel, err error) {
	err = variable.GormDb.Find(&data).Error
	for _, datum := range data {
		datum.Address = fmt.Sprintf("jdbc:%s://%s:%v/%s", datum.Type, datum.Ip, datum.Port, datum.Dbname)
	}
	return
}

func (c *CnfDataSourceModel) GetList(page, size int, search string) (data []*CnfDataSourceModel, count int64) {
	f := variable.GormDb.Model(c)
	if search != "" {
		f.Where("name like ?", "%"+search+"%")
	}
	f.Count(&count)
	f.Limit(size).Offset((page - 1) * size).Order("id desc").Find(&data)

	for _, datum := range data {
		datum.Password = ""
		datum.Address = fmt.Sprintf("jdbc:%s://%s:%v/%s", datum.Type, datum.Ip, datum.Port, datum.Dbname)
	}
	return
}

func (c *CnfDataSourceModel) Add(data CnfDataSourceModel) (err error) {
	err = variable.GormDb.Model(c).Create(&data).Error
	return
}

func (c *CnfDataSourceModel) Del(id int64) (err error) {
	result := variable.GormDb.Where("id = ?", id).Delete(c)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return gorm.ErrRecordNotFound
	}
	return
}

func (c *CnfDataSourceModel) Edit(id int64, data any) (err error) {
	// Select("*") is required so switching TLS off can persist zero values such
	// as tls_certificate_id=0 and clear legacy certificate paths. Never allow a
	// full-field update to overwrite the primary key or creation timestamp.
	result := variable.GormDb.Model(c).Where("id = ?", id).
		Select("*").Omit("id", "created_at").UpdateColumns(data)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return gorm.ErrRecordNotFound
	}
	return
}

func (c *CnfDataSourceModel) FindOne(where any, args ...any) (err error) {
	err = variable.GormDb.Where(where, args...).First(c).Error
	return
}
