package authorization

import (
	"data-safe/app/common"
	"data-safe/utils/response"
	"github.com/gin-gonic/gin"
)

// CheckTokenAuth 检查token完整性、有效性中间件
func LicenseAuth() gin.HandlerFunc {
	return func(context *gin.Context) {
		ID := common.GetMachineid()
		if err := common.ValidateCurrentLicense(ID); err != nil {
			response.ErrorLicenseFail(context, err.Error())
			return
		}
	}
}
