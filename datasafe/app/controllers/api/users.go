package api

import (
	"data-safe/app/common"
	"data-safe/app/global/consts"
	"data-safe/app/model"
	"data-safe/utils/response"
	"encoding/base64"
	"github.com/gin-gonic/gin"
	"strconv"
)

type Users struct {
}

// Login 用户登录
func (u *Users) Login(context *gin.Context) {
	userModel := new(model.SsUsersModel)
	type JSONData struct {
		UserName string `json:"username"`
		PassWord string `json:"password"`
	}
	var jsonData JSONData
	if context.ShouldBindJSON(&jsonData) != nil {
		response.Fail(context, consts.ValidatorParamsCheckFailCode, consts.ValidatorParamsCheckFailMsg, "")
		return
	}
	if jsonData.PassWord == "" {
		response.Fail(context, consts.ValidatorParamsCheckFailCode, "密码不能为空", "")
		return
	}
	encrypted, err := base64.StdEncoding.DecodeString(jsonData.PassWord)
	if err != nil {
		response.Fail(context, consts.ValidatorParamsCheckFailCode, "密码格式错误", "")
		return
	}
	jsonData.PassWord = string(common.AesDecryptECB(encrypted, []byte("1234567890123456")))
	err = userModel.Login(jsonData.UserName, jsonData.PassWord)
	if err != nil {
		response.Fail(context, consts.CurdLoginUsernameFailCode, consts.CurdLoginUsernameFailMsg, "")
		return
	}
	if userModel.Status != model.Enable {
		response.Fail(context, consts.CurdUsernameDisabledCode, consts.CurdLoginUsernameDisabledMsg, "")
		return
	}

	if userModel != nil {
		p := new(model.RabcPermission)
		permission := p.Get(userModel.UserRole, true)
		var menu []*model.RabcMenu
		if permission != nil {
			menu = permission.Menu
		}
		if userToken, err := common.ReleaseToken(*userModel); err == nil {
			data := gin.H{
				"username":      jsonData.UserName,
				"token":         userToken,
				"user_role":     userModel.UserRole,
				"user_role_str": userModel.UserRoleStr,
				"menu":          menu,
				"id":            userModel.ID,
			}
			response.Success(context, consts.CurdStatusOkMsg, data)
			return
		}
	}
	response.Fail(context, consts.CurdLoginFailCode, consts.CurdLoginFailMsg, "")
	return
}

func (u *Users) ChangePassword(c *gin.Context) {
	userModel := new(model.SsUsersModel)
	type JSONData struct {
		OldPassword string `json:"old_password"`
		NewPassword string `json:"new_password"`
	}
	var jsonData JSONData
	if c.ShouldBindJSON(&jsonData) != nil {
		response.Fail(c, consts.ValidatorParamsCheckFailCode, consts.ValidatorParamsCheckFailMsg, "")
		return
	}

	oldEncrypted, oldErr := base64.StdEncoding.DecodeString(jsonData.OldPassword)
	newEncrypted, newErr := base64.StdEncoding.DecodeString(jsonData.NewPassword)
	if oldErr != nil || newErr != nil || len(oldEncrypted) == 0 || len(newEncrypted) == 0 ||
		len(oldEncrypted)%16 != 0 || len(newEncrypted)%16 != 0 {
		response.Fail(c, consts.ValidatorParamsCheckFailCode, "密码格式错误", "")
		return
	}

	oldPassword := string(common.AesDecryptECB(oldEncrypted, []byte("1234567890123456")))
	newPassword := string(common.AesDecryptECB(newEncrypted, []byte("1234567890123456")))
	if oldPassword == "" || newPassword == "" {
		response.Fail(c, consts.ValidatorParamsCheckFailCode, "密码不能为空", "")
		return
	}
	if len([]rune(newPassword)) < 6 {
		response.Fail(c, consts.ValidatorParamsCheckFailCode, "新密码至少需要6位", "")
		return
	}
	if oldPassword == newPassword {
		response.Fail(c, consts.ValidatorParamsCheckFailCode, "新密码不能与原密码相同", "")
		return
	}

	userIdValue, exists := c.Get("userId")
	userId, ok := userIdValue.(int64)
	if !exists || !ok || userId <= 0 {
		response.ErrorTokenAuthFail(c)
		return
	}
	if userModel.CheckPassword(userId, oldPassword) != nil {
		response.Fail(c, consts.ValidatorParamsCheckFailCode, "原密码不正确", "")
		return
	}
	if userModel.ChangePassword(userId, newPassword) != nil {
		response.Fail(c, consts.CurdUpdateFailCode, consts.CurdUpdateFailMsg, "")
		return
	}
	response.Success(c, consts.CurdStatusOkMsg, nil)
	return
}

func (u *Users) Add(c *gin.Context) {
	user := new(model.SsUsersModel)
	if c.ShouldBindJSON(&user) != nil {
		response.Fail(c, consts.ValidatorParamsCheckFailCode, consts.ValidatorParamsCheckFailMsg, "")
		return
	}
	first := new(model.SsUsersModel)
	first.First(map[string]any{"username": user.Username})
	if first.ID != 0 {
		response.Fail(c, consts.ServerOccurredErrorCode, "账号已存在", "")
		return
	}
	if user.Add(user) != nil {
		response.Fail(c, consts.CurdCreatFailCode, consts.CurdCreatFailMsg, "")
		return
	}
	response.Success(c, consts.CurdStatusOkMsg, nil)
	return
}
func (u *Users) Edit(c *gin.Context) {
	user := new(model.SsUsersModel)

	var jsonData *model.SsUsersEdit

	if c.ShouldBindJSON(&jsonData) != nil {
		response.Fail(c, consts.ValidatorParamsCheckFailCode, consts.ValidatorParamsCheckFailMsg, "")
		return
	}
	if jsonData.Password != nil && *jsonData.Password == "" {
		jsonData.Password = nil
	}

	if jsonData.ID == 0 {
		userId, exists := c.Get("userId")
		if exists {
			jsonData.ID, _ = strconv.ParseInt(userId.(string), 10, 64)
		}
	}
	if jsonData.ID == 1 && jsonData.UserRole != nil {
		err := user.First(map[string]any{"id": jsonData.ID})
		if err == nil && user.UserRole != *jsonData.UserRole {
			response.Fail(c, consts.ServerOccurredErrorCode, "超级管理员不能修改角色", "")
			return
		}
	}

	if user.Edit(jsonData) != nil {
		response.Fail(c, consts.CurdUpdateFailCode, consts.CurdUpdateFailMsg, "")
		return
	}
	response.Success(c, consts.CurdStatusOkMsg, nil)
	return
}

func (u *Users) Del(c *gin.Context) {
	user := new(model.SsUsersModel)
	Params := struct {
		Id int64 `form:"id"`
	}{}
	c.BindQuery(&Params)
	first := new(model.SsUsersModel)
	first.First(map[string]any{"id": Params.Id})
	if first.UserRole == 1 {
		response.Fail(c, consts.ServerOccurredErrorCode, "系统账号不能删除", "")
		return
	}
	if user.Del(Params.Id) != nil {
		response.Fail(c, consts.CurdUpdateFailCode, consts.CurdUpdateFailMsg, "")
		return
	}
	response.Success(c, consts.CurdStatusOkMsg, nil)
	return
}

func (*Users) List(c *gin.Context) {
	Params := struct {
		Page   int    `form:"page"`
		Size   int    `form:"size"`
		Search string `form:"search"`
	}{}
	c.BindQuery(&Params)
	if Params.Page == 0 {
		Params.Page = 1
	}
	if Params.Size == 0 {
		Params.Size = 10
	}
	cnfUsers := model.SsUsersModel{}
	data, count := cnfUsers.GetList(Params.Page, Params.Size, Params.Search)
	response.Success(c, consts.CurdStatusOkMsg, map[string]any{
		"list":  data,
		"count": count,
	})
	return
}

func (*Users) Logout(c *gin.Context) {
	response.Success(c, consts.CurdStatusOkMsg, nil)
	return
}
