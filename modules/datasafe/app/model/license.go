package model

import (
	"data-safe/app/global/variable"
)

// SsLicense undefined
type SsLicense struct {
	LicenseCode string `json:"license_code" gorm:"license_code"`
	MachineId   string `json:"machine_id" gorm:"machine_id"`
	ID          int64  `json:"id" gorm:"id"`
	CreatedAt   int64  `json:"created_at" gorm:"created_at"`
}

// TableName 表名称
func (*SsLicense) TableName() string {
	return "ss_license"
}

func (c *SsLicense) Add() (err error) {
	err = variable.GormDb.Create(&c).Error
	return
}

func (c *SsLicense) FirstOrCreate() (err error) {
	err = variable.GormDb.FirstOrCreate(&c).Error
	return
}

func (c *SsLicense) First() (err error) {
	err = variable.GormDb.Order("id desc").First(&c).Error
	return
}

func (c *SsLicense) MachineIdFirst(machineId string) (err error) {
	err = variable.GormDb.Where("machine_id = ?", machineId).Order("id desc").First(&c).Error
	return
}

func (c *SsLicense) GetOne(licenseCode string) (s *SsLicense, err error) {
	err = variable.GormDb.Where("license_code = ?", licenseCode).First(&s).Error
	return
}
