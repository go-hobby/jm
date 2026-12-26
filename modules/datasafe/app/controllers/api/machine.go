package api

import (
	"data-safe/app/common"
	"data-safe/app/global/consts"
	"data-safe/app/global/variable"
	"data-safe/app/model"
	"data-safe/utils/response"
	"encoding/json"
	"log"
	"os"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/skip2/go-qrcode"
)

type Machine struct {
	ID string `json:"id,omitempty"`
}

func (*Machine) MachineId(c *gin.Context) {
	ID := common.GetMachineid()
	response.Success(c, consts.CurdStatusOkMsg, map[string]string{"machine_id": ID})
	return
}

func (*Machine) License(c *gin.Context) {
	ID := common.GetMachineid()
	var licenseCode = variable.LicenseCode
	var data common.Data
	if onlineData, err := common.LicenseOnline(common.LicenseOnlineValidationInterval); err == nil {
		data = onlineData
	} else {
		data, _ = common.LicenseValidation(ID, licenseCode)
	}
	response.Success(c, consts.CurdStatusOkMsg, data)
	return
}

func (*Machine) LicenseValidation(c *gin.Context) {
	ID := common.GetMachineid()
	type JSONData struct {
		LicenseCode string `json:"license_code"`
	}
	var jsonData JSONData
	if c.ShouldBindJSON(&jsonData) != nil {
		response.Fail(c, consts.ValidatorParamsCheckFailCode, consts.ValidatorParamsCheckFailMsg, "")
		return
	}
	if jsonData.LicenseCode == "" {
		response.Fail(c, consts.ValidatorParamsCheckFailCode, "授权码不能为空", "")
		return
	}
	var licenseCode = jsonData.LicenseCode
	if _, err := common.LicenseValidation(ID, licenseCode); err != nil {
		response.Fail(c, consts.ServerOccurredErrorCode, err.Error(), "")
		return
	}
	variable.LicenseCode = licenseCode
	ssLicense := model.SsLicense{
		CreatedAt:   time.Now().Unix(),
		LicenseCode: licenseCode,
		MachineId:   ID,
	}
	if _, err := ssLicense.GetOne(licenseCode); err != nil {
		ssLicense.Add()
	}
	common.InvalidateLicenseOnlineCache()
	go func() {
		_, _ = common.LicenseOnline(0)
	}()
	response.Success(c, consts.CurdStatusOkMsg, nil)
	return
}

func (*Machine) Qrcode(c *gin.Context) {
	ID := common.GetMachineid()
	myMap := map[string]string{"type": variable.Project, "code": ID}
	jsonData, _ := json.Marshal(myMap)
	dirPath := "/tmp"
	q, _ := qrcode.New(string(jsonData), qrcode.Medium)
	if _, err := os.Stat(dirPath); os.IsNotExist(err) {
		// 目录不存在，创建目录
		err := os.MkdirAll(dirPath, os.ModePerm)
		if err != nil {
			log.Fatalf("无法创建目录: %v", err)
		}
		log.Println("目录创建成功:", dirPath)
	}
	q.WriteFile(256, dirPath+"/"+variable.Project+"_qrcode.png")
	url := "http://" + c.Request.Host + "/static/" + variable.Project + "_qrcode.png"
	response.Success(c, consts.CurdStatusOkMsg, map[string]string{"url": url})
	return
}
