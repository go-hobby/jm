package authorization

import (
	"data-safe/app/common"
	"data-safe/app/global/variable"
	"data-safe/app/model"
	"data-safe/utils/response"
	"errors"
	"fmt"
	"github.com/gin-gonic/gin"
	"strings"
)

type HeaderParams struct {
	Authorization string `header:"Authorization" binding:"required"`
}

// CheckTokenAuth 检查token完整性、有效性中间件
func CheckTokenAuth() gin.HandlerFunc {
	return func(context *gin.Context) {
		headerParams := HeaderParams{}
		//  推荐使用 ShouldBindHeader 方式获取头参数
		if err := context.ShouldBindHeader(&headerParams); err != nil {
			response.ErrorTokenBaseInfo(context)
			return
		}
		token := strings.Split(headerParams.Authorization, " ")
		if len(token) == 2 {
			if token[0] != "Bearer" {
				response.ErrorTokenBaseInfo(context)
				return
			}
			_, claims, err := common.ParseToken(token[1])
			if err == nil {
				context.Set("userToken", claims)
				context.Set("userId", claims.UserId)
				context.Set("roleId", claims.RoleId)
				URIArray := strings.Split(context.Request.RequestURI, "?")
				url := ""
				if len(URIArray) > 0 {
					url = URIArray[0]
				}
				if err1 := auth(claims.RoleId, context.Request.Method, url); err1 != nil {
					response.ErrorAuthFail(context, err1.Error())

					return
				}
				context.Next()
			} else {
				response.ErrorTokenAuthFail(context)
			}
		} else {
			response.ErrorTokenBaseInfo(context)
		}
	}
}

// 白名单
var whiteList = map[string]struct{}{
	"/admin/restart_GET":           struct{}{},
	"/admin/apply_GET":             struct{}{},
	"/admin/status_GET":            struct{}{},
	"/admin/tables_GET":            struct{}{},
	"/admin/tableStructure_GET":    struct{}{},
	"/admin/algorithm/select_GET":  struct{}{},
	"/admin/dataSource/select_GET": struct{}{},
	"/admin/task/progress_GET":     struct{}{},
	"/admin/role/select_GET":       struct{}{},
	"/admin/license_GET":           struct{}{},
	"/admin/changePassword_PUT":    struct{}{},
}

func auth(roleId int64, method, url string) error {
	if model.IsSuperAdminRole(roleId) {
		return nil
	}
	if _, ok := whiteList[fmt.Sprintf("%s_%s", url, method)]; ok {
		return nil
	}
	if cache, ok := variable.Cache.Get(fmt.Sprintf("%s%v", variable.RoleCacheKey, roleId)); ok {
		if v, o := cache.([]*model.RabcMenu); o {
			flag := false
			for _, menu := range v {
				if menu.Method+menu.Url == method+url {
					flag = true
					continue
				}
			}
			if flag {
				return nil
			} else {
				return errors.New("权限不足")
			}
		}
	} else {
		return errors.New("权限不存在")
	}

	return errors.New("权限不存在")
}
