package api

import (
	dscommon "data-safe/app/common"
	"data-safe/app/global/consts"
	"data-safe/app/global/variable"
	"data-safe/app/model"
	"data-safe/utils/response"
	"fmt"
	"github.com/gin-gonic/gin"
	"os"
)

type ShardingSphere struct {
}

type shardingSpherePayload struct {
	ID            int64   `json:"id"`
	Username      string  `json:"username"`
	Password      *string `json:"password"`
	Name          string  `json:"name"`
	DataSourceId  int64   `json:"data_source_id"`
	DataSourceIds []int64 `json:"data_source_ids"`
	WhiteList     *string `json:"white_list"`
	BlackList     *string `json:"black_list"`
}

func (p shardingSpherePayload) dataSourceIds() []int64 {
	if len(p.DataSourceIds) > 0 {
		return p.DataSourceIds
	}
	if p.DataSourceId > 0 {
		return []int64{p.DataSourceId}
	}
	return nil
}

func validateShardingSphereDataSourceIds(dataSourceIds []int64) error {
	if len(dataSourceIds) == 0 {
		return fmt.Errorf("请至少选择一个数据源")
	}
	var count int64
	if err := variable.GormDb.Model(&model.CnfDataSourceModel{}).Where("id IN ?", dataSourceIds).Count(&count).Error; err != nil {
		return fmt.Errorf("查询数据源失败：%w", err)
	}
	if count != int64(len(dataSourceIds)) {
		return fmt.Errorf("数据源不存在")
	}
	return nil
}

func (*ShardingSphere) List(c *gin.Context) {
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
	CnfSphere := model.CnfShardingSphereModel{}
	data, count := CnfSphere.GetList(Params.Page, Params.Size, Params.Search)
	response.Success(c, consts.CurdStatusOkMsg, map[string]any{
		"list":  data,
		"count": count,
	})
	return
}

func (*ShardingSphere) Add(c *gin.Context) {
	payload := shardingSpherePayload{}
	if c.ShouldBindJSON(&payload) != nil {
		response.Fail(c, consts.ValidatorParamsCheckFailCode, consts.ValidatorParamsCheckFailMsg, "")
		return
	}
	if payload.Password == nil || *payload.Password == "" {
		response.Fail(c, consts.ServerOccurredErrorCode, "密码不允许为空", "")
		return
	}
	cnfSphere := model.CnfShardingSphereModel{}
	cnfSphere.Name = payload.Name
	cnfSphere.Username = payload.Username
	cnfSphere.Password = *payload.Password
	whiteList, err := normalizeOptionalApplicationIPList(payload.WhiteList, "白名单")
	if err != nil {
		response.Fail(c, consts.ValidatorParamsCheckFailCode, err.Error(), "")
		return
	}
	blackList, err := normalizeOptionalApplicationIPList(payload.BlackList, "黑名单")
	if err != nil {
		response.Fail(c, consts.ValidatorParamsCheckFailCode, err.Error(), "")
		return
	}
	cnfSphere.WhiteList = whiteList
	cnfSphere.BlackList = blackList
	if err := cnfSphere.SetDataSourceIds(payload.dataSourceIds()); err != nil {
		response.Fail(c, consts.ServerOccurredErrorCode, "数据源保存失败", "")
		return
	}
	if err := validateShardingSphereDataSourceIds(cnfSphere.DataSourceIds); err != nil {
		response.Fail(c, consts.ServerOccurredErrorCode, err.Error(), "")
		return
	}
	if cnfSphere.Username == "root" {
		response.Fail(c, consts.ServerOccurredErrorCode, "不允许添加root账户", "")
		return
	}
	existing := model.CnfShardingSphereModel{}
	existing.FindOne("username = ?", cnfSphere.Username)
	if existing.ID != 0 {
		response.Fail(c, consts.ServerOccurredErrorCode, "账号已存在", "")
		return
	}
	err = cnfSphere.Add(cnfSphere)
	if err != nil {
		response.Fail(c, consts.CurdCreatFailCode, consts.CurdCreatFailMsg+err.Error(), "")
		return
	}
	if err := refreshNativeProxyAfterApplicationChange(); err != nil {
		response.Fail(c, consts.ServerOccurredErrorCode, "应用已保存，但在线加载失败："+err.Error(), "")
		return
	}
	response.Success(c, consts.CurdStatusOkMsg, nil)
	return
}

func (*ShardingSphere) Del(c *gin.Context) {
	cnfSphere := model.CnfShardingSphereModel{}
	Params := struct {
		Id int64 `form:"id"`
	}{}
	c.BindQuery(&Params)
	cnfSphere.FindOne("id = ?", Params.Id)
	if cnfSphere.ID == 0 {
		response.Fail(c, consts.ServerOccurredErrorCode, "应用不存在", "")
		return
	}

	err := cnfSphere.Del(Params.Id)
	if err != nil {
		response.Fail(c, consts.CurdDeleteFailCode, consts.CurdDeleteFailMsg, "")
		return
	}
	if err := refreshNativeProxyAfterApplicationChange(); err != nil {
		response.Fail(c, consts.ServerOccurredErrorCode, "应用已删除，但在线加载失败："+err.Error(), "")
		return
	}
	response.Success(c, consts.CurdStatusOkMsg, nil)
	return
}

func (*ShardingSphere) Edit(c *gin.Context) {
	payload := shardingSpherePayload{}
	if c.ShouldBindJSON(&payload) != nil {
		response.Fail(c, consts.ValidatorParamsCheckFailCode, consts.ValidatorParamsCheckFailMsg, "")
		return
	}
	cnfSphere := model.CnfShardingSphereModel{}
	cnfSphere.Name = payload.Name
	cnfSphere.Username = payload.Username
	if err := cnfSphere.SetDataSourceIds(payload.dataSourceIds()); err != nil {
		response.Fail(c, consts.ServerOccurredErrorCode, "数据源保存失败", "")
		return
	}
	if err := validateShardingSphereDataSourceIds(cnfSphere.DataSourceIds); err != nil {
		response.Fail(c, consts.ServerOccurredErrorCode, err.Error(), "")
		return
	}
	if payload.Username == "root" {
		response.Fail(c, consts.ServerOccurredErrorCode, "禁止修改成root账户", "")
		return
	}
	existing := model.CnfShardingSphereModel{}
	existing.FindOne("username = ? AND id <> ?", payload.Username, payload.ID)
	if existing.ID != 0 {
		response.Fail(c, consts.ServerOccurredErrorCode, "账号已存在", "")
		return
	}
	updates := map[string]any{
		"name":            cnfSphere.Name,
		"username":        cnfSphere.Username,
		"data_source_id":  cnfSphere.DataSourceId,
		"data_source_ids": cnfSphere.DataSourceIdsJSON,
	}
	if payload.Password != nil && *payload.Password != "" {
		updates["password"] = *payload.Password
	}
	if payload.WhiteList != nil {
		normalized, err := normalizeApplicationIPAccessList(*payload.WhiteList, "白名单")
		if err != nil {
			response.Fail(c, consts.ValidatorParamsCheckFailCode, err.Error(), "")
			return
		}
		updates["white_list"] = normalized
	}
	if payload.BlackList != nil {
		normalized, err := normalizeApplicationIPAccessList(*payload.BlackList, "黑名单")
		if err != nil {
			response.Fail(c, consts.ValidatorParamsCheckFailCode, err.Error(), "")
			return
		}
		updates["black_list"] = normalized
	}
	err := cnfSphere.Edit(payload.ID, updates)
	if err != nil {
		response.Fail(c, consts.CurdDeleteFailCode, consts.CurdUpdateFailMsg, "")
		return
	}
	if err := refreshNativeProxyAfterApplicationChange(); err != nil {
		response.Fail(c, consts.ServerOccurredErrorCode, "应用已更新，但在线加载失败："+err.Error(), "")
		return
	}
	response.Success(c, consts.CurdStatusOkMsg, nil)
	return
}

func normalizeOptionalApplicationIPList(value *string, label string) (string, error) {
	if value == nil {
		return "", nil
	}
	return normalizeApplicationIPAccessList(*value, label)
}

func refreshNativeProxyAfterApplicationChange() error {
	if os.Getenv("JM_NATIVE_CONFIG_SOURCE") != "1" {
		return nil
	}
	return dscommon.RestartProxy()
}
