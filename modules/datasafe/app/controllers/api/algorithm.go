package api

import (
	"data-safe/app/global/consts"
	"data-safe/app/model"
	"data-safe/utils/response"
	"github.com/gin-gonic/gin"
	"regexp"
)

type Algorithm struct {
}

func (*Algorithm) List(c *gin.Context) {
	Params := struct {
		Page    int    `form:"page"`
		Size    int    `form:"size"`
		Search  string `form:"search"`
		Achieve int    `form:"achieve"`
		Type    int    `form:"type"`
	}{}
	c.BindQuery(&Params)
	if Params.Page == 0 {
		Params.Page = 1
	}
	if Params.Size == 0 {
		Params.Size = 1000
	}
	CnfAlgo := model.CnfAlgoModel{}
	data, count := CnfAlgo.GetList(Params.Page, Params.Size, Params.Search, Params.Achieve, Params.Type)
	response.Success(c, consts.CurdStatusOkMsg, map[string]any{
		"list":  data,
		"count": count,
	})
	return
}

func (*Algorithm) Select(c *gin.Context) {
	Params := struct {
		Page    int    `form:"page"`
		Size    int    `form:"size"`
		Search  string `form:"search"`
		Achieve int    `form:"achieve"`
		Type    int    `form:"type"`
	}{}
	c.BindQuery(&Params)
	if Params.Page == 0 {
		Params.Page = 1
	}
	if Params.Size == 0 {
		Params.Size = 1000
	}
	CnfAlgo := model.CnfAlgoModel{}
	data, count := CnfAlgo.GetListSelect(Params.Page, Params.Size, Params.Search, Params.Achieve, Params.Type)
	response.Success(c, consts.CurdStatusOkMsg, map[string]any{
		"list":  data,
		"count": count,
	})
	return
}
func (*Algorithm) Add(c *gin.Context) {
	cnfAlgo := model.CnfAlgoModel{}
	if c.ShouldBindJSON(&cnfAlgo) != nil {
		response.Fail(c, consts.ValidatorParamsCheckFailCode, consts.ValidatorParamsCheckFailMsg, "")
		return
	}
	if cnfAlgo.Name == "" || cnfAlgo.Value == "" {
		response.Fail(c, consts.ValidatorParamsCheckFailCode, "算法名或算法值为空", "")
		return
	}
	_, err := regexp.MatchString("^[A-Z0-9_]+$", cnfAlgo.Value)
	if err != nil {
		// 处理正则表达式错误
		response.Fail(c, consts.ValidatorParamsCheckFailCode, "算法值必须为大写字母、数字和下划线", "")
		return
	}
	cnfAlgos := model.CnfAlgoModel{}
	cnfAlgos.FindOne("name = ?", cnfAlgo.Name)
	if cnfAlgos.ID != 0 {
		response.Fail(c, consts.ServerOccurredErrorCode, "加密算法已存在", "")
		return
	}
	err = cnfAlgo.Add(cnfAlgo)
	if err != nil {
		response.Fail(c, consts.CurdCreatFailCode, consts.CurdCreatFailMsg, "")
		return
	}
	response.Success(c, consts.CurdStatusOkMsg, nil)
	return
}

func (*Algorithm) Del(c *gin.Context) {
	cnfAlgo := model.CnfAlgoModel{}

	Params := struct {
		Id int64 `form:"id"`
	}{}
	c.BindQuery(&Params)
	algo := model.CnfAlgoModel{}
	algo.FindOne(map[string]any{"id": Params.Id})
	if algo.Default == 1 {
		response.Fail(c, consts.ServerOccurredErrorCode, "系统算法不能删除", "")
		return
	}
	err := cnfAlgo.Del(Params.Id)
	if err != nil {
		response.Fail(c, consts.CurdDeleteFailCode, consts.CurdDeleteFailMsg, "")
		return
	}
	response.Success(c, consts.CurdStatusOkMsg, nil)
	return
}

func (*Algorithm) Edit(c *gin.Context) {
	cnfAlgo := model.CnfAlgoModel{}
	if c.ShouldBindJSON(&cnfAlgo) != nil {
		response.Fail(c, consts.ValidatorParamsCheckFailCode, consts.ValidatorParamsCheckFailMsg, "")
		return
	}
	if cnfAlgo.Name == "" || cnfAlgo.Value == "" {
		response.Fail(c, consts.ValidatorParamsCheckFailCode, "算法名或算法值为空", "")
		return
	}
	_, err := regexp.MatchString("^[A-Z0-9_]+$", cnfAlgo.Value)
	if err != nil {
		// 处理正则表达式错误
		response.Fail(c, consts.ValidatorParamsCheckFailCode, "算法值必须为大写字母、数字和下划线", "")
		return
	}
	cnfStrategy := model.CnfStrategyModel{}
	cnfStrategy.FindOne(map[string]any{"algo_id": cnfAlgo.ID})
	if cnfStrategy.ID != 0 {
		response.Fail(c, consts.ServerOccurredErrorCode, "当前算法正在使用在不能操作", "")
		return
	}
	cnfAlgos := model.CnfAlgoModel{}
	cnfAlgos.FindOne("name = ? AND id <> ?", cnfAlgo.Name, cnfAlgo.ID)
	if cnfAlgos.ID != 0 {
		response.Fail(c, consts.ServerOccurredErrorCode, "加密算法已存在", "")
		return
	}
	algo := model.CnfAlgoModel{}
	algo.FindOne(map[string]any{"id": cnfAlgo.ID})
	if algo.Default == 1 {
		response.Fail(c, consts.ServerOccurredErrorCode, "系统算法不能操作", "")
		return
	}
	err = cnfAlgo.Edit(cnfAlgo)
	if err != nil {
		response.Fail(c, consts.CurdDeleteFailCode, consts.CurdDeleteFailMsg, "")
		return
	}
	response.Success(c, consts.CurdStatusOkMsg, nil)
	return
}
