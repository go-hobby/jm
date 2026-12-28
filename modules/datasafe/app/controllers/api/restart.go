package api

import (
	"data-safe/app/common"
	"data-safe/app/global/consts"
	"data-safe/app/global/variable"
	"data-safe/app/model"
	"data-safe/utils/gorm"
	"data-safe/utils/response"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"gopkg.in/yaml.v3"
)

type Restart struct {
}

type YamlData struct {
	DatabaseName string        `json:"databaseName" yaml:"databaseName"`
	DataSources  map[string]Ds `json:"dataSources" yaml:"dataSources"`
	Rules        RulesData     `json:"rules" yaml:"rules"`
}

type RulesData struct {
	SINGLE  []map[string]any  `json:"!SINGLE" yaml:"!SINGLE"`
	MASK    *[]map[string]any `json:"!MASK,omitempty" yaml:"!MASK,omitempty"`
	ENCRYPT *[]map[string]any `json:"!ENCRYPT,omitempty" yaml:"!ENCRYPT,omitempty"`
}

// url: jdbc:mysql://192.168.55.20:3506/srun4k?useSSL=false&characterEncoding=utf-8
type Ds struct {
	Url                           string `json:"url" yaml:"url"`
	Username                      string `json:"username" yaml:"username"`
	Password                      string `json:"password" yaml:"password"`
	ConnectionTimeoutMilliseconds int    `json:"connectionTimeoutMilliseconds" yaml:"connectionTimeoutMilliseconds"`
	IdleTimeoutMilliseconds       int    `json:"idleTimeoutMilliseconds" yaml:"idleTimeoutMilliseconds"`
	MaxLifetimeMilliseconds       int    `json:"maxLifetimeMilliseconds" yaml:"maxLifetimeMilliseconds"`
	MaxPoolSize                   int    `json:"maxPoolSize" yaml:"maxPoolSize"`
	MinPoolSize                   int    `json:"minPoolSize" yaml:"minPoolSize"`
}

func buildShardingSphereJDBCURL(source *model.CnfDataSourceModel) string {
	if isPostgresDataSource(source.Type) {
		schema := strings.TrimSpace(source.Schema)
		if schema == "" {
			schema = "public"
		}
		sslMode := "disable"
		if strings.TrimSpace(source.CaPath) != "" {
			sslMode = "verify-full"
		}
		return fmt.Sprintf(
			"jdbc:postgresql://%s:%d/%s?currentSchema=%s&sslmode=%s",
			source.Ip, source.Port, source.Dbname, url.QueryEscape(schema), sslMode,
		)
	}
	commonParams := "allowMultiQueries=true&clobberStreamingResults=true&characterEncoding=UTF-8&jdbcCompliantTruncation=false&sessionVariables=sql_mode%3D%27STRICT_TRANS_TABLES%27"
	truststorePath := shardingSphereTruststorePath(source)
	if truststorePath == "" {
		return fmt.Sprintf("%s?useSSL=false&%s", source.Address, commonParams)
	}

	return fmt.Sprintf(
		"%s?useSSL=true&requireSSL=true&verifyServerCertificate=true&trustCertificateKeyStoreUrl=%s&trustCertificateKeyStorePassword=changeit&trustCertificateKeyStoreType=PKCS12%s&%s",
		source.Address,
		normalizeJDBCFileURL(truststorePath),
		shardingSphereTLSProtocolParam(source),
		commonParams,
	)
}

func shardingSphereTruststorePath(source *model.CnfDataSourceModel) string {
	if path := strings.TrimSpace(source.TruststorePath); path != "" {
		return path
	}
	return strings.TrimSpace(source.CaPath)
}

func normalizeJDBCFileURL(path string) string {
	path = strings.TrimSpace(path)
	if strings.HasPrefix(strings.ToLower(path), "file:") {
		return path
	}
	return "file:" + path
}

func shardingSphereTLSProtocolParam(source *model.CnfDataSourceModel) string {
	version := strings.TrimSpace(source.MysqlTLSVersion)
	if version == "" {
		version = strings.TrimSpace(variable.Conf["mysql_tls_version"])
	}
	if version == "" {
		version = strings.TrimSpace(os.Getenv("DATASAFE_MYSQL_TLS_VERSION"))
	}
	if version == "" {
		return ""
	}
	return "&enabledTLSProtocols=" + url.QueryEscape(version)
}

type Global struct {
	Authority     Authority      `json:"authority" yaml:"authority"`
	Props         map[string]any `json:"props" yaml:"props"`
	SqlFederation map[string]any `json:"sqlFederation" yaml:"sqlFederation"`
	SqlParser     map[string]any `json:"sqlParser" yaml:"sqlParser"`
}

type Authority struct {
	Privilege Privilege `json:"privilege"`
	Users     []User    `json:"user"`
}
type User struct {
	Password string `json:"password"`
	User     string `json:"user"`
}

type Privilege struct {
	Type  string
	Props map[string]string
}

var props = []string{"information_schema", "mysql"}

var restartVersion = -1
var applyVersion = -1

type proxyApplyTarget struct {
	DatabaseName   string
	DataSource     Ds
	EncryptTables  map[string]any
	Encryptors     map[string]any
	MaskTables     map[string]any
	MaskAlgorithms map[string]any
}

type proxyPublishOptions struct {
	action   string
	version  *int
	activate func([]proxyApplyTarget) error
}

func buildProxyUsers(sphereData []*model.ShardingSphereList, dataSourceMap map[int64]*model.CnfDataSourceModel) ([]User, string) {
	users := make([]User, 0, len(sphereData))
	mappings := make([]string, 0, len(sphereData)*(len(props)+2))
	seenMappings := make(map[string]struct{}, len(sphereData)*(len(props)+2))
	addMapping := func(mapping string) {
		if _, exists := seenMappings[mapping]; exists {
			return
		}
		seenMappings[mapping] = struct{}{}
		mappings = append(mappings, mapping)
	}
	for _, datum := range sphereData {
		users = append(users, User{Password: datum.Password, User: datum.Username})
		for _, prop := range props {
			addMapping(datum.Username + "@%=" + prop)
		}
		dataSourceIds := datum.DataSourceIds
		if len(dataSourceIds) == 0 && datum.DataSourceId > 0 {
			dataSourceIds = []int64{datum.DataSourceId}
		}
		for _, dataSourceId := range dataSourceIds {
			if source, ok := dataSourceMap[dataSourceId]; ok {
				addMapping(datum.Username + "@%=" + source.Name)
			}
		}
	}
	return users, strings.Join(mappings, ",")
}

func addEncryptorAlgorithm(encryptor map[string]any, v *model.CnfAlgoModel) {
	switch v.Value {
	case "AES":
		encryptor[fmt.Sprintf("aes_encryptor_%v", v.ID)] = map[string]any{
			"props": map[string]any{
				"aes-key-value": v.Keys, "digest-algorithm-name": "SHA-1", "key-id": v.ID,
			},
			"type": "AES",
		}
	case "AES_LIKE":
		encryptor[fmt.Sprintf("aes_encryptor_%v", v.ID)] = map[string]any{
			"props": map[string]any{
				"aes-key-value": v.Keys, "digest-algorithm-name": "SHA-1", "key-id": v.ID,
			},
			"type": "AES_LIKE",
		}
		encryptor[fmt.Sprintf("like_encryptor_%v", v.ID)] = map[string]any{
			"type": "AES.ENCRYPT.LIKE.FIXTURE",
			"props": map[string]any{
				"aes-key-value": v.Keys, "digest-algorithm-name": "SHA-1",
			},
		}
	case "SM4", "SM4_LIKE":
		encryptor[fmt.Sprintf("sm4_encryptor_%v", v.ID)] = map[string]any{
			"props": map[string]any{
				"sm4-key":     v.Keys,
				"sm4-iv":      v.Keys,
				"sm4-mode":    "CBC",
				"sm4-padding": "PKCS5Padding",
				"key-id":      v.ID,
			},
			"type": v.Value,
		}
		if v.Value == "SM4_LIKE" {
			encryptor[fmt.Sprintf("like_encryptor_%v", v.ID)] = map[string]any{
				"type": "SM4.ENCRYPT.LIKE.FIXTURE",
				"props": map[string]any{
					"sm4-key": v.Keys,
				},
			}
		}
	case "SM4-A":
		encryptor[fmt.Sprintf("sm4_encryptor_%v", v.ID)] = map[string]any{
			"props": map[string]any{
				"sm4-key":     v.Keys,
				"sm4-iv":      v.Keys,
				"sm4-mode":    "ECB",
				"sm4-padding": "PKCS7Padding",
				"key-id":      v.ID,
			},
			"type": "SM4-A",
		}
	case "RC4", "RC4_LIKE":
		encryptor[fmt.Sprintf("rc4_encryptor_%v", v.ID)] = map[string]any{
			"props": map[string]any{
				"rc4-key-value": v.Keys,
				"key-id":        v.ID,
			},
			"type": v.Value,
		}
		if v.Value == "RC4_LIKE" {
			encryptor[fmt.Sprintf("like_encryptor_%v", v.ID)] = map[string]any{
				"type": "RC4.ENCRYPT.LIKE.FIXTURE",
				"props": map[string]any{
					"rc4-key-value": v.Keys,
				},
			}
		}
	}
}

func (r *Restart) Restart(c *gin.Context) {
	r.publish(c, proxyPublishOptions{
		action:  "restart",
		version: &restartVersion,
		activate: func([]proxyApplyTarget) error {
			return common.RestartProxy()
		},
	})
}

func (r *Restart) Apply(c *gin.Context) {
	r.publish(c, proxyPublishOptions{
		action:   "apply",
		version:  &applyVersion,
		activate: applyProxyRules,
	})
}

func (r *Restart) publish(c *gin.Context, options proxyPublishOptions) {
	versionStr := c.DefaultQuery("version", "0")
	version, _ := strconv.Atoi(versionStr)
	if *options.version == version {
		response.Success(c, consts.CurdStatusOkMsg, nil)
		return
	}
	if version == 0 {
		version = int(time.Now().Unix())
		*options.version = version
	}
	if os.Getenv("JM_NATIVE_CONFIG_SOURCE") == "1" {
		// Unified jm reloads DataSafe tables directly in memory. Avoid
		// generating legacy YAML or invoking Java service scripts.
		if err := common.RestartProxy(); err != nil {
			response.Fail(c, consts.ServerOccurredErrorCode, err.Error(), "")
			return
		}
		response.Success(c, consts.CurdStatusOkMsg, nil)
		return
	}
	token := c.GetHeader("Authorization")
	ip := variable.Conf["serverip"]
	localOnly := c.GetHeader("X-DATASAFE-LOCAL-ONLY") == "1"
	if !localOnly && ip != "" {
		ips := strings.Split(ip, ",")
		for _, v := range ips {
			v := v // 避免闭包捕获问题
			go func() {
				client := &http.Client{}
				url := fmt.Sprintf("http://%s:%d/admin/%s?version=%v", v, variable.Prot, options.action, version)
				req, err := http.NewRequest("GET", url, nil)
				if err != nil {
					fmt.Printf("创建请求失败: %v\n", err)
					return
				}

				req.Header.Set("Authorization", token)

				resp, err := client.Do(req)
				if err != nil {
					fmt.Printf("请求失败: %v\n", err)
					return
				}
				defer resp.Body.Close()

				fmt.Printf("%s 重启请求已发送，状态码: %d\n", v, resp.StatusCode)
			}()
		}
	}
	basePath := variable.EncryptDir
	//fmt.Println(basePath)
	defer func() {
		//捕获panic，并恢复程序使其继续运行
		if err := recover(); err != nil {
			fmt.Println(err)
		}
	}()
	dir := basePath + "conf"      // 要搜索的目录
	substr := "database-encrypt-" // 要搜索的字符串
	proxySetting, err := model.LoadProxySetting()
	if err != nil {
		response.Fail(c, consts.ServerOccurredErrorCode, "读取运行设置失败", "")
		return
	}
	proxyTuning := currentProxyTuning()
	err = common.DeleteFilesContaining(dir, substr)
	if err != nil {
		fmt.Printf("错误: %s\n", err.Error()+dir)
	}
	CnfSphere := model.CnfShardingSphereModel{}
	sphereData := CnfSphere.All()

	var global = Global{
		Authority: Authority{
			Privilege: Privilege{
				Type:  "DATABASE_PERMITTED",
				Props: map[string]string{"user-database-mappings": "root@127.0.0.1=*,"}},
			Users: make([]User, 0),
		},
		Props: map[string]any{
			"proxy-frontend-executor-size": proxyTuning.FrontendExecutorSize,
			"proxy-server-version":         proxySetting.ProxyServerVersion,
			"proxy-server-version-suffix":  proxySetting.ProxyServerVersionSuffix,
		},

		SqlFederation: map[string]any{"executionPlanCache": map[string]any{
			"initialCapacity": 2000, "maximumSize": 65535,
		}, "sqlFederationEnabled": false},
		SqlParser: map[string]any{"parseTreeCache": map[string]any{
			"initialCapacity": 128, "maximumSize": 1024,
		}, "sqlStatementCache": map[string]any{
			"initialCapacity": 2000, "maximumSize": 65535,
		}},
	}

	// 获取数据源
	cnfDataSource := model.CnfDataSourceModel{}
	dataSource := cnfDataSource.ALL()
	var y YamlData
	y.DataSources = make(map[string]Ds)
	algo := new(model.CnfAlgoModel)
	algoData := algo.All(map[string]any{"achieve": 1})
	var algoDataMap = make(map[int64]*model.CnfAlgoModel)
	var algoV = make(map[string]struct{})
	for _, datum := range algoData {
		algoDataMap[datum.ID] = datum
		algoV[datum.Value] = struct{}{}
	}
	strategy := new(model.CnfStrategyModel)
	var dataSourceMap = make(map[int64]*model.CnfDataSourceModel)
	applyTargets := make([]proxyApplyTarget, 0, len(dataSource))
	for _, source := range dataSource {
		_, err1 := gorm.GetDataSourceDB(source.ID, dataSourceDSN(source))
		if err1 != nil {
			continue
		}
		dataSourceMap[source.ID] = source
		y.DatabaseName = source.Name
		y.DataSources["ds_0"] = Ds{
			Url:                           buildShardingSphereJDBCURL(source),
			Username:                      source.Username,
			Password:                      source.Password,
			ConnectionTimeoutMilliseconds: proxyTuning.ConnectionTimeoutMilliseconds,
			IdleTimeoutMilliseconds:       60000,
			MaxLifetimeMilliseconds:       1800000,
			MaxPoolSize:                   proxyTuning.MaxPoolSize,
			MinPoolSize:                   proxyTuning.MinPoolSize,
		}
		//	encryptorsRules := make([]map[string]any, 0)
		maskRules := make([]map[string]any, 0)
		strategyData := strategy.ALL(map[string]any{"data_source_id": source.ID, "status": 1})
		strategyDataMap := map[string][]*model.StrategyList{}

		for _, datum := range strategyData {
			strategyDataMap[datum.Table] = append(strategyDataMap[datum.Table], datum)
		}
		tables := make(map[string]any)
		maskTables := make(map[string]any)
		var allExist bool
		usedEncryptorIDs := make(map[int64]struct{})
		encryptor := make(map[string]any)
		maskAlgorithms := make(map[string]any)
		for k, v := range strategyDataMap {
			columns := make(map[string]map[string]any)
			maskColumns := make(map[string]map[string]any)
			for _, list := range v {
				if vue, ok := algoDataMap[list.AlgoId]; ok {
					if vue.Type == 1 {
						encryptorName := ""
						flag := false
						if strings.Contains(vue.Value, "LIKE") {
							flag = true
						}
						if strings.Contains(vue.Value, "AES") {
							encryptorName = fmt.Sprintf("aes_encryptor_%v", vue.ID)
						}
						if strings.Contains(vue.Value, "SM4") {
							encryptorName = fmt.Sprintf("sm4_encryptor_%v", vue.ID)
						}
						if strings.Contains(vue.Value, "RC4") {
							encryptorName = fmt.Sprintf("rc4_encryptor_%v", vue.ID)
						}
						if encryptorName == "" {
							continue
						}
						usedEncryptorIDs[vue.ID] = struct{}{}
						columns[list.Columns] = map[string]any{
							"cipher": map[string]string{
								"encryptorName": encryptorName, //获取加密的方式
								"name":          list.Columns,
							},
						}
						if flag {
							columns[list.Columns] = map[string]any{
								"cipher": map[string]string{
									"encryptorName": encryptorName, //获取加密的方式
									"name":          list.Columns,
								},
								"likeQuery": map[string]string{
									"encryptorName": fmt.Sprintf("like_encryptor_%v", vue.ID),
									"name":          list.Columns + "@@@",
								},
							}
						}
					}
					if vue.Type == 2 {
						encryptorName := fmt.Sprintf("mask_%v", list.Id)
						maskColumns[list.Columns] = map[string]any{
							"maskAlgorithm": encryptorName,
						}
						if vue.Value == "MD5" {
							maskAlgorithms[fmt.Sprintf("mask_%v", list.Id)] = map[string]any{
								"type": "MD5",
								"props": map[string]any{
									"key-id": list.Id,
									"salt":   list.ReplaceChar,
								},
							}
						}
						if vue.Value == "KEEP_FIRST_N_LAST_M" {
							maskAlgorithms[fmt.Sprintf("mask_%v", list.Id)] = map[string]any{
								"type": "KEEP_FIRST_N_LAST_M",
								"props": map[string]any{
									"first-n":      list.N,
									"last-m":       list.M,
									"replace-char": list.ReplaceChar,
									"key-id":       list.Id,
								},
							}
						}

						if vue.Value == "KEEP_FROM_X_TO_Y" {
							maskAlgorithms[fmt.Sprintf("mask_%v", list.Id)] = map[string]any{
								"type": "KEEP_FROM_X_TO_Y",
								"props": map[string]any{
									"from-x":       list.N,
									"to-y":         list.M,
									"replace-char": list.ReplaceChar,
									"key-id":       list.Id,
								},
							}
						}
						if vue.Value == "MASK_FIRST_N_LAST_M" {
							maskAlgorithms[fmt.Sprintf("mask_%v", list.Id)] = map[string]any{
								"type": "MASK_FIRST_N_LAST_M",
								"props": map[string]any{
									"first-n":      list.N,
									"last-m":       list.M,
									"replace-char": list.ReplaceChar,
									"key-id":       list.Id,
								},
							}
						}
						if vue.Value == "MASK_FROM_X_TO_Y" {
							maskAlgorithms[fmt.Sprintf("mask_%v", list.Id)] = map[string]any{
								"type": "MASK_FROM_X_TO_Y",
								"props": map[string]any{
									"from-x":       list.N,
									"to-y":         list.M,
									"replace-char": list.ReplaceChar,
									"key-id":       list.Id,
								},
							}
						}

						if vue.Value == "MASK_BEFORE_SPECIAL_CHARS" {
							maskAlgorithms[fmt.Sprintf("mask_%v", list.Id)] = map[string]any{
								"type": "MASK_BEFORE_SPECIAL_CHARS",
								"props": map[string]any{
									"special-chars": list.SpecialChar,
									"replace-char":  list.ReplaceChar,
									"key-id":        list.Id,
								},
							}
						}
						if vue.Value == "MASK_AFTER_SPECIAL_CHARS" {
							maskAlgorithms[fmt.Sprintf("mask_%v", list.Id)] = map[string]any{
								"type": "MASK_AFTER_SPECIAL_CHARS",
								"props": map[string]any{
									"special-chars": list.SpecialChar,
									"replace-char":  list.ReplaceChar,
									"key-id":        list.Id,
								},
							}
						}

					}
					allExist = true

				}
			}
			if len(columns) != 0 {
				tables[k] = map[string]any{"columns": columns}
			}
			if len(maskColumns) != 0 {
				maskTables[k] = map[string]any{"columns": maskColumns}
			}
		}
		//encryptor := make(map[string]any)
		//maskAlgorithms := make(map[string]any)
		if allExist {
			for _, v := range algoDataMap {
				if _, used := usedEncryptorIDs[v.ID]; !used {
					continue
				}
				addEncryptorAlgorithm(encryptor, v)
			}
		}

		if len(tables) > 0 && len(encryptor) > 0 {
			encrypt := []map[string]any{
				{
					"tables": tables,
				},
				{
					"encryptors": encryptor,
				},
			}
			y.Rules.ENCRYPT = &encrypt
		}

		y.Rules.SINGLE = []map[string]any{{
			"tables": []string{"*.*"},
		}}

		if len(maskTables) > 0 && len(maskAlgorithms) > 0 {
			maskRules = []map[string]any{{
				"tables": maskTables,
			}, {
				"maskAlgorithms": maskAlgorithms,
			},
			}
			y.Rules.MASK = &maskRules

		}
		applyTargets = append(applyTargets, proxyApplyTarget{
			DatabaseName:   source.Name,
			DataSource:     y.DataSources["ds_0"],
			EncryptTables:  tables,
			Encryptors:     encryptor,
			MaskTables:     maskTables,
			MaskAlgorithms: maskAlgorithms,
		})
		dataEncrypt, errEncrypt := yaml.Marshal(&y)

		if errEncrypt != nil {
			log.Fatalf("error: %v", err)
		}

		filenameEncrypt := basePath + "conf/database-encrypt-" + source.Name + ".yaml"
		errEncrypt = os.WriteFile(filenameEncrypt, dataEncrypt, 0644)
		if errEncrypt != nil {
			log.Fatalf("error: %v", err)
		}
		err = common.ReplaceFileStr(filenameEncrypt, map[string]string{
			"'!SINGLE':":        "   - !SINGLE",
			"- tables:":         "      tables:",
			"- encryptors:":     "      encryptors:",
			"'!MASK':":          "   - !MASK",
			"- maskAlgorithms:": "      maskAlgorithms:",
			" '!ENCRYPT':":      "   - !ENCRYPT",
			"- '!tables':":      "      tables",
		})

		if err != nil {
			log.Fatalf("error: %v", err)
		}
	}

	global.Authority.Users = append(global.Authority.Users, User{"root", "root@127.0.0.1"})
	proxyUsers, userDatabaseMappings := buildProxyUsers(sphereData, dataSourceMap)
	global.Authority.Users = append(global.Authority.Users, proxyUsers...)
	if userDatabaseMappings != "" {
		global.Authority.Privilege.Props["user-database-mappings"] = global.Authority.Privilege.Props["user-database-mappings"] + userDatabaseMappings
	}
	data, err := yaml.Marshal(&global)
	if err != nil {
		log.Fatalf("error: %v", err)
	}
	filename := basePath + "conf/global.yaml"
	err = os.WriteFile(filename, data, 0644)
	if err != nil {
		log.Fatalf("error: %v", err)
	}
	if options.action == "apply" && len(dataSource) > 0 && len(applyTargets) == 0 {
		response.Fail(c, consts.ServerOccurredErrorCode, "没有可在线发布的数据源，请检查数据源连接", "")
		return
	}
	if options.activate != nil {
		if err := options.activate(applyTargets); err != nil {
			response.Fail(c, consts.ServerOccurredErrorCode, err.Error(), "")
			return
		}
	}
	response.Success(c, consts.CurdStatusOkMsg, nil)
	return
}

func (*Restart) Status(c *gin.Context) {
	status, _ := common.CheckPortStatus(variable.ProxyPort)
	response.Success(c, consts.CurdStatusOkMsg, map[string]any{"status": status})
	return
}
