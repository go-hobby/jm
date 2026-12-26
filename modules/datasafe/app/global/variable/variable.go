package variable

import (
	cache2 "data-safe/utils/cache"
	"os"
	"strings"

	"go.uber.org/zap"
	"gorm.io/gorm"
)

// Version is the jm installation package and product version.
var Version = "v2.0.0"
var BasePath string // 定义项目的根目录
// 全局日志指针
var ZapLog *zap.Logger

var Project = "srun-security"

var Subject = "srun4k"

var LicenseUrl = "https://license.srun.com/query"

var LicenseSalt = "54424c321a0474083ddcbce0738a39c2"

var LicenseCode = ""

var ProxyPort = 3307

// 全局配置文件
var Conf = make(map[string]string)

var GormDb *gorm.DB // 全局gorm的客户端连接

var PingStatus bool

var Cache *cache2.Cache

var RoleCacheKey = "role:cache:key_"

var Dir = "/home"

var EncryptDir = "/home"

var Prot = 8089

func init() {
	// 1.初始化程序根目录
	if curPath, err := os.Getwd(); err == nil {
		// 路径进行处理，兼容单元测试程序程序启动时的奇怪路径
		if len(os.Args) > 1 && strings.HasPrefix(os.Args[1], "-test") {
			BasePath = strings.Replace(strings.Replace(curPath, `\test`, "", 1), `/test`, "", 1)
		} else {
			BasePath = curPath
		}
	} else {

	}
}
