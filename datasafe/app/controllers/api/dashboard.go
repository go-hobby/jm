package api

import (
	"data-safe/app/global/consts"
	"data-safe/app/model"
	"data-safe/utils/response"
	"github.com/gin-gonic/gin"
	"time"
)

type Dashboard struct {
}

type GrowthTrend struct {
	Value     int64  `json:"value"`
	Total     int64  `json:"total"`
	CreatedAt string `json:"created_at"`
	Forecast  bool   `json:"forecast"`
}

func reverseSlice(s []GrowthTrend) {
	for i, j := 0, len(s)-1; i < j; i, j = i+1, j-1 {
		s[i], s[j] = s[j], s[i]
	}
}
func (*Dashboard) Summary(context *gin.Context) {
	type EncryptionAlgorithms struct {
		List  []*model.Strategy `json:"list"`
		Count int               `json:"count"`
	}
	type returnData struct {
		DataCount           int64                `json:"data_count"`
		DataSourceCount     int64                `json:"data_source_count"`
		EncryptFieldCount   int64                `json:"encrypt_field_count"`
		Protect             []model.Protect      `json:"protect"`
		EncryptFieldTop     []map[string]any     `json:"encrypt_field_top"`
		EncryptionAlgorithm EncryptionAlgorithms `json:"encryption_algorithm"`
		GrowthTrend         []GrowthTrend        `json:"growth_trend"`
	}

	cnfDataSource := model.CnfDataSourceModel{}
	ssCountTime := model.SsCountTimeModel{}
	ssCount := model.SsCountModel{}
	cnfStrategy := model.CnfStrategyModel{}
	encryptionAlgorithm := EncryptionAlgorithms{}
	encryptionAlgorithm.List, encryptionAlgorithm.Count = cnfStrategy.GetEncryptionAlgorithmCount(1)

	ssCountTimeData, ssCountTimeData1 := ssCountTime.GetCount(model.PROTECT_KEY)
	dataCount := ssCount.GetCount(model.PROTECT_KEY)
	protect := make([]model.Protect, len(ssCountTimeData))

	var count, increase int64
	for k, v := range ssCountTimeData {
		protect[k].Value = v.Value
		t := time.Unix(v.CreatedAt, 0)
		protect[k].CreatedAt = t.Format("01-02")
	}
	protectLen := len(ssCountTimeData1)
	growthTrend := make([]GrowthTrend, 0)
	if protectLen > 0 {
		var total int64
		//var num int64
		for i := protectLen - 1; i >= 0; i-- {
			if i == protectLen-1 {
				total = dataCount
			} else {
				if total > 0 {
					total -= ssCountTimeData1[i+1].Value
				}
				if total < 0 {
					total = 0
				}
			}

			t := time.Unix(ssCountTimeData1[i].CreatedAt, 0)
			CreatedAt := t.Format("01-02")
			growthTrend = append(growthTrend, GrowthTrend{
				Value:     ssCountTimeData1[i].Value,
				Total:     total,
				CreatedAt: CreatedAt,
			})
			if i == 7 {
				count = dataCount - total
				break
			}

		} /*
			if protectLen > 8 {
				i := protectLen - 8
				growthTrend = growthTrend[i:]
			}*/
		reverseSlice(growthTrend)
		now := time.Now()
		today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local)
		if count == 0 {
			if len(protect) > 0 {
				count = protect[0].Value
			}
		} else {
			increase = count / 8
		}

		var increaseCount int64
		for i := 1; i < 8; i++ {
			increaseCount += increase
			today = today.Add(24 * time.Hour)
			growthTrend = append(growthTrend, GrowthTrend{
				Value:     0,
				Total:     increaseCount + dataCount,
				CreatedAt: today.Format("01-02"),
				Forecast:  true,
			})
		}
		if len(growthTrend) > 15 {
			growthTrend = growthTrend[len(growthTrend)-15:]
		}
	}
	data := returnData{
		dataCount,
		cnfDataSource.GetCount(),
		cnfStrategy.GetCount(0),
		protect,
		cnfStrategy.GetEncryptionTop(1),
		encryptionAlgorithm,
		growthTrend,
	}

	response.Success(context, consts.CurdStatusOkMsg, data)
	return
}
