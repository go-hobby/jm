package api

import (
	"data-safe/app/global/consts"
	"data-safe/app/model"
	"data-safe/utils/response"
	"github.com/gin-gonic/gin"
)

type Role struct {
}

func (*Role) All(c *gin.Context) {
	data := new(model.RabcRole).All(nil)
	response.Success(c, consts.CurdStatusOkMsg, data)
	return
}
func (*Role) Select(c *gin.Context) {
	data := new(model.RabcRole).Select()
	response.Success(c, consts.CurdStatusOkMsg, data)
	return
}
func (*Role) List(c *gin.Context) {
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
	data, count := new(model.RabcRole).List(Params.Page, Params.Size, Params.Search)
	response.Success(c, consts.CurdStatusOkMsg, map[string]any{
		"list":  data,
		"count": count,
	})
	return
}
func (*Role) Details(c *gin.Context) {
	Params := struct {
		ID int64 `form:"id"`
	}{}
	c.BindQuery(&Params)
	data := new(model.RabcRole).Details(Params.ID)
	response.Success(c, consts.CurdStatusOkMsg, data)
	return
}
func (*Role) Menu(c *gin.Context) {
	m := new(model.RabcMenu)
	data := m.Get("`id`,`name`,`parent`,`path`,`order`,`url`,`method`,`is_menu`", nil)
	response.Success(c, consts.CurdStatusOkMsg, data)
	return
}

func (*Role) Add(c *gin.Context) {
	type Params struct {
		Name        string `json:"name,omitempty"`
		MenuIds     string `json:"menu_ids,omitempty"`
		Description string `json:"description,omitempty"`
	}
	var jsonData Params
	if err := c.ShouldBindJSON(&jsonData); err != nil {
		response.Fail(c, consts.ValidatorParamsCheckFailCode, consts.ValidatorParamsCheckFailMsg+err.Error(), "")
		return
	}
	if jsonData.MenuIds == "" {
		response.Fail(c, consts.ServerOccurredErrorCode, "角色权限不能为空", "")
		return
	}
	r := new(model.RabcRole)
	role := r.GetOne("`name` = ?", jsonData.Name)

	if role.ID != 0 {
		response.Fail(c, consts.ServerOccurredErrorCode, jsonData.Name+"角色已存在", "")
		return
	}
	err := r.Add(jsonData.Name, jsonData.MenuIds, jsonData.Description)
	if err != nil {
		response.Fail(c, consts.CurdCreatFailCode, consts.CurdCreatFailMsg+err.Error(), "")
		return
	}
	response.Success(c, consts.CurdStatusOkMsg, nil)
	return
}
func (*Role) Del(c *gin.Context) {
	Params := struct {
		Id int64 `form:"id"`
	}{}

	if err := c.BindQuery(&Params); err != nil {
		response.Fail(c, consts.ValidatorParamsCheckFailCode, consts.ValidatorParamsCheckFailMsg+err.Error(), "")
		return
	}
	r := new(model.RabcRole)
	if Params.Id == 1 {
		response.Fail(c, consts.ServerOccurredErrorCode, "系统角色不能删除", "")
		return
	}
	u := new(model.SsUsersModel)
	if u.First("user_role = ?", Params.Id) == nil {
		response.Fail(c, consts.ServerOccurredErrorCode, "角色正在使用中", "")
		return
	}
	err := r.Del(Params.Id)
	if err != nil {
		response.Fail(c, consts.CurdDeleteFailCode, consts.CurdDeleteFailMsg, "")
		return
	}
	response.Success(c, consts.CurdStatusOkMsg, nil)
	return
}

func (*Role) Edit(c *gin.Context) {
	type Params struct {
		ID          int64  `json:"id,omitempty"`
		Name        string `json:"name,omitempty"`
		MenuIds     string `json:"menu_ids,omitempty"`
		Description string `json:"description,omitempty"`
	}
	var jsonData Params
	if err := c.ShouldBindJSON(&jsonData); err != nil {
		response.Fail(c, consts.ValidatorParamsCheckFailCode, consts.ValidatorParamsCheckFailMsg+err.Error(), "")
		return
	}

	if jsonData.ID == 1 {
		response.Fail(c, consts.ServerOccurredErrorCode, "系统角色不能修改", "")
		return
	}
	r := new(model.RabcRole)
	role := r.GetOne("`name` = ? AND id <> ?", jsonData.Name, jsonData.ID)
	if role.ID != 0 {
		response.Fail(c, consts.ServerOccurredErrorCode, jsonData.Name+"角色已存在", "")
		return
	}
	err := r.Edit(jsonData.ID, jsonData.Name, jsonData.MenuIds, jsonData.Description)
	if err != nil {
		response.Fail(c, consts.CurdDeleteFailCode, consts.CurdUpdateFailMsg, "")
		return
	}
	response.Success(c, consts.CurdStatusOkMsg, nil)
	return
}
