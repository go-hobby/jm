package common

import (
	"bufio"
	"crypto/aes"
	"crypto/md5"
	"data-safe/app/global/variable"
	"data-safe/app/model"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/denisbrodbeck/machineid"
	jwt "github.com/dgrijalva/jwt-go"
)

// 定义一个jwt加密的密钥
var jwtKey = []byte("a_secret_crect")

// 定义token的Claims
type Claims struct {
	UserId int64
	RoleId int64
	jwt.StandardClaims
}

// 登录成功之后就调用这个方法来释放token
func ReleaseToken(user model.SsUsersModel) (string, error) {
	//定义token的过期时间:7天
	expirationTime := time.Now().Add(7 * 24 * time.Hour)
	claims := &Claims{
		UserId: user.ID,
		RoleId: user.UserRole,
		StandardClaims: jwt.StandardClaims{
			ExpiresAt: expirationTime.Unix(),
			IssuedAt:  time.Now().Unix(), //token发放的时间
			Issuer:    variable.Project,  //发放人
			Subject:   variable.Subject,  //主题
		},
	}
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	//使用jwt密钥来生成token
	tokenString, err := token.SignedString(jwtKey)
	if err != nil {
		return "", err
	}
	return tokenString, nil
}

// 定义一个函数用来解析token
func ParseToken(tokenString string) (*jwt.Token, *Claims, error) {
	claims := &Claims{}

	token, err := jwt.ParseWithClaims(tokenString, claims, func(token *jwt.Token) (any, error) {
		return jwtKey, nil
	})

	return token, claims, err
}
func ReplaceFileStr(filename string, repMap map[string]string) error {
	// 读取文件内容
	data, err := os.ReadFile(filename)
	if err != nil {
		return err
	}

	// 将文件内容转换为字符串切片，以便逐行处理
	lines := strings.Split(string(data), "\n")
	for i, line := range lines {
		for k, v := range repMap {
			if strings.Contains(line, k) {
				lines[i] = v
			}
		}

	}
	// 将修改后的行写回文件
	file, err := os.Create(filename)
	if err != nil {
		return err
	}
	defer file.Close()

	writer := bufio.NewWriter(file)
	for _, line := range lines {
		_, err = writer.WriteString(line + "\n")
		if err != nil {
			return err
		}
	}

	return writer.Flush()
}

func GetMachineid() string {
	if id, err := machineid.ID(); err == nil {
		return id
	} else {
		variable.ZapLog.Error(fmt.Sprintf("获取机器码错误%s", err.Error()))
		return ""
	}
}

type Data struct {
	Version     string `json:"version"`
	Status      int    `json:"status"`
	Msg         string `json:"msg"`
	Project     string `json:"project"`
	MachineId   string `json:"machine_id"`
	LicenseCode string `json:"license_code"`
	ApplyTime   int64  `json:"apply_time"`
	ExpireTime  int64  `json:"expire_time"`
	LicenseType string `json:"license_type"`
	ServerTime  int64  `json:"server_time"`
}

type Data1 struct {
	Project     string `json:"project"`
	MachineId   string `json:"machine_id"`
	LicenseCode string `json:"license_code"`
	ApplyTime   int64  `json:"apply_time"`
	ExpireTime  int64  `json:"expire_time"`
	LicenseType string `json:"license_type"`
	ServerTime  int64  `json:"server_time"`
}
type LicenseData struct {
	Status int    `json:"status"`
	Msg    string `json:"msg"`
	Data   Data1  `json:"data"`
}

const LicenseOnlineValidationInterval = 5 * time.Minute
const licenseValidationCacheTTL = time.Second

var (
	licenseHTTPClient = &http.Client{Timeout: 10 * time.Second}
	licenseState      = struct {
		sync.RWMutex
		code                string
		validationCheckedAt time.Time
		validationCode      string
		validationMachineID string
		validationErr       error
	}{}
	onlineLicenseCache = struct {
		sync.Mutex
		lastChecked time.Time
		data        Data
		err         error
	}{}
)

func HttpGet(baseURL string, keys map[string]string) (data Data, err error) {
	// 参数
	params := url.Values{}
	for s, s2 := range keys {
		params.Add(s, s2)

	}
	now := time.Now()
	data.Msg = "未授权"
	data.Status = -1
	data.Project = variable.Project
	data.MachineId = keys["machine_id"]
	data.Version = variable.Version
	data.ServerTime = now.Unix()
	var result LicenseData
	u, err := url.ParseRequestURI(baseURL)
	if err != nil {
		return
	}
	u.RawQuery = params.Encode()
	// 发起GET请求
	resp, err := licenseHTTPClient.Get(u.String())
	if err != nil {
		variable.PingStatus = false
		return
	}
	defer resp.Body.Close()

	// 读取响应内容
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		variable.PingStatus = false
		return
	}
	err = json.Unmarshal(body, &result)
	if err != nil {
		variable.PingStatus = false
		fmt.Println("Error unmarshalling JSON:", err)
		return
	}
	variable.PingStatus = true
	//fmt.Println(result)
	data.Msg = result.Msg
	data.Status = result.Status
	if result.Status == 0 || result.Status == 1 {
		data.ExpireTime = result.Data.ExpireTime
		data.ServerTime = result.Data.ServerTime
		data.LicenseType = result.Data.LicenseType
		data.LicenseCode = result.Data.LicenseCode
		if strings.TrimSpace(result.Data.LicenseCode) != "" {
			SetLicenseCode(result.Data.LicenseCode)
		}
		l := model.SsLicense{
			LicenseCode: data.LicenseCode,
			MachineId:   data.MachineId,
		}
		l.FirstOrCreate()
	}
	return

}

// LicenseOnline returns the cached online license result. A new remote request
// is made only when the cached result is older than maxAge.
func LicenseOnline(maxAge time.Duration) (Data, error) {
	onlineLicenseCache.Lock()
	defer onlineLicenseCache.Unlock()

	if !onlineLicenseCache.lastChecked.IsZero() &&
		time.Since(onlineLicenseCache.lastChecked) < maxAge {
		return onlineLicenseCache.data, onlineLicenseCache.err
	}
	licenseCode := CurrentLicenseCode()
	if licenseCode == "" {
		return Data{}, errors.New("未授权")
	}

	checkedAt := time.Now()
	data, err := HttpGet(variable.LicenseUrl, map[string]string{
		"machine_id":   GetMachineid(),
		"project":      variable.Project,
		"license_code": licenseCode,
	})
	onlineLicenseCache.lastChecked = checkedAt
	onlineLicenseCache.data = data
	onlineLicenseCache.err = err
	return data, err
}

func InvalidateLicenseOnlineCache() {
	onlineLicenseCache.Lock()
	onlineLicenseCache.lastChecked = time.Time{}
	onlineLicenseCache.data = Data{}
	onlineLicenseCache.err = nil
	onlineLicenseCache.Unlock()
}

func SetLicenseCode(code string) {
	code = strings.TrimSpace(code)
	licenseState.Lock()
	licenseState.code = code
	variable.LicenseCode = code
	licenseState.validationCheckedAt = time.Time{}
	licenseState.validationCode = ""
	licenseState.validationMachineID = ""
	licenseState.validationErr = nil
	licenseState.Unlock()
}

func CurrentLicenseCode() string {
	licenseState.RLock()
	code := licenseState.code
	licenseState.RUnlock()
	return code
}

func InvalidateLicenseValidationCache() {
	licenseState.Lock()
	licenseState.validationCheckedAt = time.Time{}
	licenseState.validationCode = ""
	licenseState.validationMachineID = ""
	licenseState.validationErr = nil
	licenseState.Unlock()
}

// ValidateCurrentLicense verifies the configured license code against the
// current machine, project, signature and expiration date. A one-second cache
// keeps per-command proxy enforcement cheap while code changes invalidate the
// cache immediately.
func ValidateCurrentLicense(machineID string) error {
	now := time.Now()
	licenseState.RLock()
	code := licenseState.code
	if licenseState.validationCode == code &&
		licenseState.validationMachineID == machineID &&
		!licenseState.validationCheckedAt.IsZero() &&
		now.Sub(licenseState.validationCheckedAt) < licenseValidationCacheTTL {
		err := licenseState.validationErr
		licenseState.RUnlock()
		return err
	}
	licenseState.RUnlock()

	_, err := LicenseValidation(machineID, code)

	licenseState.Lock()
	if licenseState.code == code {
		licenseState.validationCheckedAt = now
		licenseState.validationCode = code
		licenseState.validationMachineID = machineID
		licenseState.validationErr = err
	}
	licenseState.Unlock()
	return err
}

func StartLicenseOnlineValidation(interval time.Duration) {
	if interval <= 0 {
		interval = LicenseOnlineValidationInterval
	}
	go func() {
		_, _ = LicenseOnline(0)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for range ticker.C {
			_, _ = LicenseOnline(0)
		}
	}()
}

func LicenseValidation(machineId, licenseCode string) (data Data, err error) {
	now := time.Now()
	data.Project = variable.Project
	data.MachineId = machineId
	data.Version = variable.Version
	data.ServerTime = now.Unix()
	data.LicenseCode = licenseCode
	if licenseCode == "" {
		data.Msg = "未授权"
		data.Status = -1
		err = errors.New("未授权")
		return
	}
	replacedStr := strings.ReplaceAll(licenseCode, "-", "")
	l := len(replacedStr)
	if l < 6 {
		data.Msg = "授权码长度错误"
		data.Status = 1
		err = errors.New("授权码长度错误")
		return
	}
	licenseDate := replacedStr[l-6:]
	license := replacedStr[0 : l-6]
	signStr := fmt.Sprintf("%s:%s:%s:%s", machineId, variable.Project, licenseDate, variable.LicenseSalt)

	h := md5.New()
	h.Write([]byte(signStr)) // 需要加密的字符串为
	cipherStr := h.Sum(nil)
	signMd5 := hex.EncodeToString(cipherStr)
	/*fmt.Println(signMd5)
	fmt.Println(license)*/
	if signMd5[0:len(signMd5)-6] != license {
		data.Msg = "授权不合法"
		data.Status = 1
		err = errors.New("授权不合法")
		return
	}
	dateTime := fmt.Sprintf("20%s 23:59:59", licenseDate)
	t, err := time.ParseInLocation("20060102 15:04:05", dateTime, time.Local)
	if err != nil {
		err = fmt.Errorf("Error parsing time: %s\n", err)
		return
	}
	//fmt.Println(t.UTC().Unix())
	timestamp := t.UTC().Unix()

	if data.ServerTime > timestamp {
		data.Status = 1
		data.ExpireTime = timestamp
		data.Msg = "授权过期"
		err = errors.New("授权过期")
		return
	}
	data.ExpireTime = timestamp
	//data.ServerTime = now.Unix()
	data.LicenseType = "test"
	if timestamp > 4102329600 {
		data.LicenseType = "prod"
	}
	data.Status = 0
	data.Msg = "授权有效"
	return

}

func AesDecryptECB(encrypted []byte, key []byte) (decrypted []byte) {
	cipher, _ := aes.NewCipher(key)
	decrypted = make([]byte, len(encrypted))
	//
	for bs, be := 0, cipher.BlockSize(); bs < len(encrypted); bs, be = bs+cipher.BlockSize(), be+cipher.BlockSize() {
		cipher.Decrypt(decrypted[bs:be], encrypted[bs:be])
	}

	//	cipher.Decrypt(decrypted[0:16], encrypted[0:16])
	if len(decrypted) > 0 {
		return removeNullValue(decrypted)
	}
	return []byte{}

}
func removeNullValue(slice []byte) []byte {
	var output []byte
	for _, element := range slice {
		// 0 代表 nil，不能包含nil值
		if element != 0 && element > 31 { //if condition satisfies add the elements in new slice
			output = append(output, element)
		}
	}
	return output //slice with no nil-values
}

func CheckPortStatus(port int) (bool, error) {
	address := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	conn, err := net.DialTimeout("tcp", address, time.Second)
	if err != nil {
		return false, nil
	}
	_ = conn.Close()
	return true, nil
}

func DeleteFilesContaining(dir, substr string) error {
	return filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if !info.IsDir() && strings.Contains(info.Name(), substr) {
			os.Remove(path)
		}
		return nil
	})
}

func RestartProxy() error {
	switch os.Getenv("SRUN_PROXY_RELOAD_MODE") {
	case "container":
		reloadFile := os.Getenv("SRUN_PROXY_RELOAD_FILE")
		if reloadFile == "" {
			reloadFile = "/opt/srun/runtime/reload-proxy"
		}
		tmpFile := reloadFile + ".tmp"
		if err := os.WriteFile(tmpFile, []byte(time.Now().Format(time.RFC3339Nano)), 0644); err != nil {
			return fmt.Errorf("创建 Proxy 重载标记失败: %w", err)
		}
		if err := os.Rename(tmpFile, reloadFile); err != nil {
			return fmt.Errorf("提交 Proxy 重载标记失败: %w", err)
		}
		return nil
	case "systemd":
		output, err := exec.Command("systemctl", "restart", "srun-shardingsphere.service").CombinedOutput()
		if err != nil {
			return fmt.Errorf("重启 ShardingSphere 服务失败: %w, output: %s", err, output)
		}
		return nil
	}

	basePath := variable.EncryptDir
	stop := basePath + "bin/stop.sh"

	// 使用exec.Command执行脚本
	cmd := exec.Command("bash", stop)
	cmd.Env = append(os.Environ(),
		"JAVA_HOME=/usr/local/jdk/jdk-17.0.1",
		"PATH=/usr/local/jdk/jdk-17.0.1/bin:"+os.Getenv("PATH"),
	)
	output, err := cmd.CombinedOutput() // 获取执行结果和错误信息

	// 输出结果
	if err != nil {
		fmt.Printf("Execution2 error: %s\nOutput: %s\n", err, output)
	} else {
		fmt.Printf("Output: %s\n", output)
	}
	start := basePath + "bin/start.sh"

	// 使用exec.Command执行脚本
	cmd = exec.Command("bash", start, "-p", fmt.Sprintf("%d", variable.ProxyPort), "-f")
	cmd.Env = append(os.Environ(),
		"JAVA_HOME=/usr/local/jdk/jdk-17.0.1",
		"PATH=/usr/local/jdk/jdk-17.0.1/bin:"+os.Getenv("PATH"),
	)
	output, err = cmd.CombinedOutput() // 获取执行结果和错误信息

	// 输出结果
	if err != nil {
		fmt.Printf("Execution4 error: %s\nOutput: %s\n", err, output)
	} else {
		fmt.Printf("Output: %s\n", output)
	}
	return err
}
