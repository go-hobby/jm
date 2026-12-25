package model

import (
	"crypto/md5"
	"data-safe/app/global/variable"
	"encoding/hex"
)

const Enable = 1

type SsUsersModel struct {
	ID          int64  `json:"id" gorm:"id"`                 // ID
	Username    string `json:"username" gorm:"username"`     // 用户名
	RealName    string `json:"real_name" gorm:"real_name"`   // 真实名
	Password    string `json:"password" gorm:"password"`     // 密码
	CreatedAt   int64  `json:"created_at" gorm:"created_at"` // 创建时间
	UpdatedAt   int64  `json:"updated_at" gorm:"updated_at"` // 更新时间
	Status      int8   `json:"status" gorm:"status"`         // 状态 1:正常 2:禁用
	UserRole    int64  `json:"user_role" gorm:"user_role"`
	UserRoleStr string `json:"user_role_str" gorm:"-"`
}

type SsUsersEdit struct {
	ID       int64   `json:"id" gorm:"-"`                        // ID
	Username string  `json:"username" gorm:"-"`                  // 用户名
	RealName string  `json:"real_name" gorm:"real_name"`         // 真实名
	Password *string `json:"password,omitempty" gorm:"password"` // 密码
	Status   int8    `json:"status" gorm:"status"`               // 状态 1:正常 2:禁用
	UserRole *int64  `json:"user_role" gorm:"user_role"`
}

// 表名
func (u *SsUsersModel) TableName() string {
	return "ss_user"
}
func (u *SsUsersModel) First(where any, args ...any) error {
	err := variable.GormDb.Where(where, args...).First(u).Error
	return err
}
func (u *SsUsersModel) Login(username, password string) error {
	h := md5.New()
	h.Write([]byte(password)) // 需要加密的字符串为 123456
	cipherStr := h.Sum(nil)
	password = hex.EncodeToString(cipherStr)
	err := variable.GormDb.Where("username = ? and password = ?", username, password).First(u).Error
	if err != nil {
		return err
	}
	role := &RabcRole{}
	variable.GormDb.Model(&role).Where("id = ?", u.UserRole).Select("name").First(&role)
	u.UserRoleStr = role.Name
	return nil
}

func (u *SsUsersModel) GetList(page, size int, search string) (data []*SsUsersModel, count int64) {
	f := variable.GormDb.Model(u)
	if search != "" {
		f.Where("username like ?", "%"+search+"%")
	}
	f.Count(&count)
	f.Limit(size).Offset((page - 1) * size).Find(&data)
	roleId := make([]int64, len(data))
	for i, datum := range data {
		roleId[i] = datum.UserRole
	}
	var role []RabcRole
	variable.GormDb.Model(new(RabcRole)).Where("id in ?", roleId).Find(&role)
	var roleMap = make(map[int64]RabcRole)
	for _, i2 := range role {
		roleMap[i2.ID] = i2
	}
	for _, datum := range data {
		datum.Password = "**********"
		if v, ok := roleMap[datum.UserRole]; ok {
			datum.UserRoleStr = v.Name
		}
	}

	return
}

func (u *SsUsersModel) ChangePassword(userId any, password string) error {
	h := md5.New()
	h.Write([]byte(password)) // 需要加密的字符串为 123456
	cipherStr := h.Sum(nil)
	password = hex.EncodeToString(cipherStr)
	err := variable.GormDb.Model(u).Where("id = ?", userId).Update("password", password).Error
	if err != nil {
		return err
	}
	return nil
}

func (u *SsUsersModel) CheckPassword(userId int64, password string) error {
	h := md5.New()
	h.Write([]byte(password))
	password = hex.EncodeToString(h.Sum(nil))
	return variable.GormDb.Where("id = ? and password = ?", userId, password).First(u).Error
}

func (u *SsUsersModel) Add(data *SsUsersModel) error {
	pass := data.Password
	data.Status = 1
	h := md5.New()
	h.Write([]byte(pass)) // 需要加密的字符串为 123456
	cipherStr := h.Sum(nil)
	pass = hex.EncodeToString(cipherStr)
	data.Password = pass
	err := variable.GormDb.Create(&data).Error
	if err != nil {
		return err
	}
	return nil
}

func (u *SsUsersModel) Edit(data *SsUsersEdit) error {
	if data.Password != nil && *data.Password != "" {
		pass := *data.Password
		h := md5.New()
		h.Write([]byte(pass)) // 需要加密的字符串为 123456
		cipherStr := h.Sum(nil)
		pass = hex.EncodeToString(cipherStr)
		*data.Password = pass
	}

	err := variable.GormDb.Model(u).Where("id = ?", data.ID).Updates(&data).Error
	if err != nil {
		return err
	}
	return nil
}

func (u *SsUsersModel) Del(id int64) error {
	err := variable.GormDb.Where("id = ?", id).Delete(u).Error
	if err != nil {
		return err
	}
	return nil
}
