package bootstrap

import (
	"data-safe/app/common"
	"data-safe/app/global/variable"
	"data-safe/app/model"
	"data-safe/migrations"
	"data-safe/utils/cache"
	"data-safe/utils/zap_factory"
	"errors"
	"fmt"
	"regexp"

	"go.uber.org/zap/zapcore"

	"data-safe/utils/gorm"

	"os"
	"strconv"
	"strings"
)

// 检查项目必须的非编译目录是否存在，避免编译后调用的时候缺失相关目录
func checkRequiredFolders() {

}

func GetFileSetting(path string) (result map[string]string, err error) {
	result = make(map[string]string)
	file, err := os.Open(path)
	if err != nil {
		return
	}

	defer file.Close()
	fileInfo, _ := file.Stat()
	buffer := make([]byte, fileInfo.Size())
	_, err = file.Read(buffer)
	if err != nil {
		return
	}

	var rg = regexp.MustCompile(`(?U)["'].*["']`)

	lines := strings.Split(string(buffer), "\n")
	for _, line := range lines {
		line = strings.Trim(line, "\r\n")
		mapFields := strings.Split(line, "=")
		if len(mapFields) == 2 {
			// 处理值
			res := rg.FindString(mapFields[1])
			if res != "" {
				result[mapFields[0]] = strings.Trim(res, "\"")
			}
		}
	}

	if len(result) == 0 {
		err = errors.New(fmt.Sprintf("读取配置文件[%s]失败:未匹配到值", path))
	}
	return
}

// Initialize loads encrypt.conf, connects the DataSafe configuration database,
// and runs migrations. The unified jm binary invokes it explicitly.
func Initialize() {
	explicitDSN := strings.TrimSpace(os.Getenv("JM_DATASAFE_DSN"))
	result, confErr := GetFileSetting(resolveEncryptConfPath())
	if confErr != nil && explicitDSN == "" {
		panic("DataSafe配置文件错误" + confErr.Error())
	}
	if result == nil {
		result = map[string]string{}
	}
	variable.Conf = result
	variable.ZapLog = zap_factory.CreateZapFactory(ZapLogHandler)

	dsn := explicitDSN
	if dsn == "" {
		var err error
		dsn, err = gorm.BuildDataSafeControlDSN(result)
		if err != nil {
			panic("DataSafe数据库配置错误" + err.Error())
		}
	}
	if explicitDSN == "" && !gorm.IsPostgresDSN(dsn) {
		username := variable.Conf["username"]
		password := variable.Conf["password"]
		host := variable.Conf["hostname"]
		port := variable.Conf["port"]
		dbName := variable.Conf["dbname"]
		serverDSN := gorm.BuildMysqlDSN(
			username, password, host, port, "", "10s",
			variable.Conf["mysql_tls_ca_file"], variable.Conf["mysql_tls_version"],
		)
		if err := gorm.EnsureMysqlDatabase(serverDSN, dbName); err != nil {
			panic("mysql数据库创建失败" + err.Error())
		}
	}
	var err error
	variable.GormDb, err = gorm.GetSqlDriver(dsn)
	if err != nil {
		panic("DataSafe数据库连接失败" + err.Error())
	}
	if err := migrations.Run(variable.GormDb); err != nil {
		panic("数据库迁移失败" + err.Error())
	}
	ensureConfiguredDataSource()
	variable.Cache = cache.NewCache()
	variable.Dir = variable.Conf["dir"]
	variable.EncryptDir = variable.Conf["encryptDir"]
	if variable.Dir == "" {
		variable.Dir = "/srun3/"
	}
	if variable.EncryptDir == "" {
		variable.EncryptDir = "/srun3/etc/srun4k-encryption/generated/"
	}
	// 全局角色
	data := new(model.RabcPermission).Cache()
	for _, datum := range data {
		variable.Cache.Set(fmt.Sprintf(variable.RoleCacheKey+"%v", datum.RoleId), datum.Menu)
	}
	license := new(model.SsLicense)
	license.MachineIdFirst(common.GetMachineid())
	common.SetLicenseCode(license.LicenseCode)
}

func ensureConfiguredDataSource() {
	if os.Getenv("DATASAFE_AUTO_DATASOURCE") != "1" {
		return
	}
	host := strings.TrimSpace(variable.Conf["datasource_hostname"])
	dbname := strings.TrimSpace(variable.Conf["datasource_dbname"])
	username := strings.TrimSpace(variable.Conf["datasource_username"])
	if host == "" || dbname == "" || username == "" {
		return
	}
	name := strings.TrimSpace(variable.Conf["datasource_name"])
	if name == "" {
		name = dbname
	}
	port, err := strconv.ParseInt(strings.TrimSpace(variable.Conf["datasource_port"]), 10, 64)
	if err != nil || port <= 0 {
		variable.ZapLog.Error("自动数据源端口配置错误")
		return
	}
	existing := new(model.CnfDataSourceModel)
	if err := existing.FindOne(map[string]any{"name": name}); err == nil && existing.ID > 0 {
		if err := existing.Edit(existing.ID, map[string]any{
			"type":     "mysql",
			"ip":       host,
			"port":     port,
			"username": username,
			"password": variable.Conf["datasource_password"],
			"dbname":   dbname,
		}); err != nil {
			variable.ZapLog.Error("更新默认数据源失败：" + err.Error())
		}
		return
	}
	source := model.CnfDataSourceModel{
		Name:     name,
		Type:     "mysql",
		Ip:       host,
		Port:     port,
		Username: username,
		Password: variable.Conf["datasource_password"],
		Dbname:   dbname,
	}
	if err := source.Add(source); err != nil {
		variable.ZapLog.Error("自动登记默认数据源失败：" + err.Error())
	}
}

func resolveEncryptConfPath() string {
	if path := strings.TrimSpace(os.Getenv("SRUN4K_ENCRYPT_CONF")); path != "" {
		return path
	}
	if _, err := os.Stat("/srun3/etc/srun4k-encryption/encrypt.conf"); err == nil {
		return "/srun3/etc/srun4k-encryption/encrypt.conf"
	}
	if _, err := os.Stat("encrypt.conf"); err == nil {
		return "encrypt.conf"
	}
	return "modules/datasafe/encrypt.conf"
}

func ZapLogHandler(entry zapcore.Entry) error {

	// 参数 entry 介绍
	// entry  参数就是单条日志结构体，主要包括字段如下：
	//Level      日志等级
	//Time       当前时间
	//LoggerName  日志名称
	//Message    日志内容
	//Caller     各个文件调用路径
	//Stack      代码调用栈

	//这里启动一个协程，hook丝毫不会影响程序性能，
	//go func(paramEntry zapcore.Entry) {
	//fmt.Println("   hook ....，你可以在这里继续处理系统日志....")
	//fmt.Printf("%#+v\n", paramEntry)
	//}(entry)
	return nil
}
