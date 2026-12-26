package common

import (
	"bufio"
	"crypto/aes"
	"crypto/md5"
	"data-safe/app/global/variable"
	"data-safe/app/model"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/denisbrodbeck/machineid"
	jwt "github.com/dgrijalva/jwt-go"
)

// 定义一个jwt加密的密钥
var jwtKey = []byte("a_secret_crect")

var (
	processRestartMu sync.Mutex
	processRestartFn func()
)

func SetProcessRestart(handler func()) {
	processRestartMu.Lock()
	defer processRestartMu.Unlock()
	processRestartFn = handler
}

func RequestProcessRestart() error {
	processRestartMu.Lock()
	handler := processRestartFn
	processRestartMu.Unlock()
	if handler == nil {
		return errors.New("当前进程不支持管理端重启")
	}
	go func() {
		time.Sleep(800 * time.Millisecond)
		handler()
	}()
	return nil
}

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
	machineIDOnce.Do(func() {
		id, err := machineid.ID()
		if err != nil {
			if variable.ZapLog != nil {
				variable.ZapLog.Error(fmt.Sprintf("获取机器码错误%s", err.Error()))
			}
			return
		}
		machineIDValue = id
	})
	return machineIDValue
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
const licenseValidationCacheTTL = 5 * time.Second

var ErrRemoteLicenseDisabled = errors.New("远程在线授权已关闭")

// machineIDOnce caches the host identifier for the process lifetime. On Linux
// machineid.ID reads /etc/machine-id (and fallback files) on every call; the
// proxy validates the license on every command, so an uncached lookup became
// the dominant hot-path syscall and allocation source.
var (
	machineIDOnce  sync.Once
	machineIDValue string
)

type licenseSnapshot struct {
	code                string
	validationCode      string
	validationMachineID string
	validationCheckedAt time.Time
	validationErr       error
}

var (
	licenseStatePtr atomic.Pointer[licenseSnapshot]
	licenseUpdateMu sync.Mutex
)

func HttpGet(_ string, _ map[string]string) (Data, error) {
	return Data{}, ErrRemoteLicenseDisabled
}

// LicenseOnline is retained for callers compiled against older packages.
// Remote online authorization is disabled and this function never performs a
// network request.
func LicenseOnline(_ time.Duration) (Data, error) {
	return Data{}, ErrRemoteLicenseDisabled
}

func InvalidateLicenseOnlineCache() {}

func SetLicenseCode(code string) {
	code = strings.TrimSpace(code)
	licenseUpdateMu.Lock()
	licenseStatePtr.Store(&licenseSnapshot{code: code})
	variable.LicenseCode = code
	licenseUpdateMu.Unlock()
}

func CurrentLicenseCode() string {
	snapshot := licenseStatePtr.Load()
	if snapshot == nil {
		return ""
	}
	return snapshot.code
}

func InvalidateLicenseValidationCache() {
	licenseUpdateMu.Lock()
	code := ""
	if snapshot := licenseStatePtr.Load(); snapshot != nil {
		code = snapshot.code
	}
	licenseStatePtr.Store(&licenseSnapshot{code: code})
	licenseUpdateMu.Unlock()
}

// ValidateCurrentLicense verifies the configured license code against the
// current machine, project, signature and expiration date. A one-second cache
// keeps per-command proxy enforcement cheap while code changes invalidate the
// cache immediately.
func ValidateCurrentLicense(machineID string) error {
	now := time.Now()
	if snapshot := licenseStatePtr.Load(); snapshot != nil &&
		snapshot.validationCode == snapshot.code &&
		snapshot.validationMachineID == machineID &&
		!snapshot.validationCheckedAt.IsZero() &&
		now.Sub(snapshot.validationCheckedAt) < licenseValidationCacheTTL {
		return snapshot.validationErr
	}

	licenseUpdateMu.Lock()
	defer licenseUpdateMu.Unlock()
	current := licenseStatePtr.Load()
	if current == nil {
		current = &licenseSnapshot{}
	}
	now = time.Now()
	if current.validationCode == current.code &&
		current.validationMachineID == machineID &&
		!current.validationCheckedAt.IsZero() &&
		now.Sub(current.validationCheckedAt) < licenseValidationCacheTTL {
		return current.validationErr
	}
	_, err := LicenseValidation(machineID, current.code)

	updated := *current
	updated.validationCheckedAt = now
	updated.validationCode = current.code
	updated.validationMachineID = machineID
	updated.validationErr = err
	licenseStatePtr.Store(&updated)
	return err
}

func StartLicenseOnlineValidation(_ time.Duration) {}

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
