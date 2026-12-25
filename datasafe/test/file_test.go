package test

import (
	"bufio"
	"crypto/aes"
	"crypto/rand"
	"data-safe/app/common"
	"data-safe/app/model"
	"encoding/json"

	"gopkg.in/yaml.v3"

	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io/ioutil"
	"log"
	"math/big"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode"
	"unicode/utf8"
)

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
		if element != 0 && element != 10 && element != 4 { //if condition satisfies add the elements in new slice
			output = append(output, element)
		}
	}
	return output //slice with no nil-values
}

func GetKey() string {
	const letters = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ1234567890"
	b := make([]byte, 64)
	for i := range b {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(letters))))
		if err != nil {
			return ""
		}
		b[i] = letters[n.Int64()]
	}
	return string(b)

}
func GenerateOrderNumber() string {
	// 使用时间戳作为订单号的一部分
	timestamp := time.Now().UnixNano() / 1e6

	// 生成一个随机数作为订单号的另一部分
	randomNum, _ := rand.Int(rand.Reader, big.NewInt(1000000))

	// 将时间戳和随机数拼接成字符串，作为订单号
	return fmt.Sprintf("%d%06d", timestamp, randomNum)
}

var base64Pattern = regexp.MustCompile(`^[a-zA-Z0-9_+/]+={0,3}$`)

func IsBase641(input string) bool {
	if base64Pattern.MatchString(input) {
		return true
	} else {
		return false
	}
}
func deleteFilesContaining(dir, substr string) error {
	return filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if !info.IsDir() && strings.Contains(info.Name(), substr) {
			err := os.Remove(path)
			if err != nil {
				fmt.Printf("无法删除文件: %s\n", err)
			} else {
				fmt.Printf("文件已删除: %s\n", path)
			}
		}
		return nil
	})
}
func TestFile444(t *testing.T) {
	//orderNumber := GenerateOrderNumber()
	/*	dir := "/Users/lzc/shard/DataSafe" // 要搜索的目录
		substr := "database-encrypt-"      // 要搜索的字符串
		err := deleteFilesContaining(dir, substr)
		if err != nil {
			fmt.Printf("错误: %s\n", err)
		}*/
	fmt.Println(common.LicenseValidation("a41224538c1c45fbb3b9a1140c8cd442", "6658268d-c3ed-6574-e956-27cc67990120"))
}

func DecodeHexOrBase64(content string) ([]byte, error) {
	dat := []byte(content)
	isHex := true
	for _, v := range dat {
		if v >= 48 && v <= 57 || v >= 65 && v <= 70 || v >= 97 && v <= 102 {
			// isHex = true
		} else {
			isHex = false
			break
		}
	}
	if isHex {
		d, err := hex.DecodeString(content)
		if len(d) == 0 || err != nil {
			return base64.StdEncoding.DecodeString(content)
		}
		return d, err
	} else {
		return base64.StdEncoding.DecodeString(content)
	}
}
func SplitStr(str string, maxLen int) []string {
	var chunks []string
	runes := []rune(str)
	length := utf8.RuneCountInString(str)
	if length <= maxLen {
		chunks = append(chunks, str)
		return chunks
	}

	chunkLen := 0
	var chunk []rune
	for _, r := range runes {
		if chunkLen == maxLen {
			chunks = append(chunks, string(chunk))
			chunk = nil
			chunkLen = 0
		}
		chunkLen += len([]rune(string(r)))
		chunk = append(chunk, r)
	}
	chunks = append(chunks, string(chunk))

	return chunks
}

var S = "!@#$%^&*()_+1234567890-`~QWERTYUIOP[]{}ASDFGHJKL;:ZXCVBNM<>,./?qwertyuiopasdfghjklzxcvbnm"

func TestFile1(t *testing.T) {
	str := "Y8QT KGYQ EW+A 0FQ yta0 u 7e YVC0ci2TOUMSUJmiuj,TOUocuj81+k,miuj,MYUJUSU|^|7437b0fbe4137b0c0858130e36406d9aa6345f986c2e563c8c540b8c24b3f05ca79b333d39a50ee9a5aca8cd5f221fb7|^|"
	fmt.Println(utf8.RuneCountInString(str))
	r1 := []rune(str)
	fmt.Println(r1[0])
	maxLen := 1
	fmt.Println(len(str))
	//le := utf8.RuneCountInString(str)

	// 252 = 1755
	//fmt.Println(base64.StdEncoding.EncodeToString([]byte(str)))
	//maxLen := 3
	s := ""
	chunks := SplitStr(str, maxLen)
	for _, chunk := range chunks {
		r := []rune(chunk)
		if len(r) < 1 {
			continue
		}
		var str1 string
		if int(r[0]) < 255 {
			str1 = chunk + "@*"
		} else {
			str1 = chunk
		}
		ll := r[0] % 89
		str2 := string(S[ll])
		fmt.Println(str2)

		e := base64.StdEncoding.EncodeToString([]byte(str1))
		s += strings.ToLower(e)
		s += str2
		//fmt.Println(chunk)
		//fmt.Println(strings.ToLower(e))
	}

	s = strings.ReplaceAll(s, "=", "")
	s += "|^|"
	fmt.Println(s)
	fmt.Println(len(s))

}

// 不能判断一定是，可以判断一定不是。判断方式，base64只包含特定字符;解码再转码，查验是否相等。目前貌似没有能一定判断是的方法，有的话请指正，感谢。
func JudgeBase6411(str string) bool {
	pattern := "^([A-Za-z0-9+/]{4})*([A-Za-z0-9+/]{4}|[A-Za-z0-9+/]{3}=|[A-Za-z0-9+/]{2}==)$"
	matched, err := regexp.MatchString(pattern, str)
	if err != nil {
		return false
	}
	if !(len(str)%4 == 0 && matched) {
		return false
	}
	unCodeStr, err := base64.StdEncoding.DecodeString(str)
	if err != nil {
		return false
	}
	tranStr := base64.StdEncoding.EncodeToString(unCodeStr)
	//return str==base64.StdEncoding.EncodeToString(unCodeStr)
	if str == tranStr {
		return true
	}
	return false
}
func isBase641(str string) bool {
	//	lens := len(str)

	b, err := base64.StdEncoding.DecodeString(str)
	if err != nil {
		return false
	}
	fmt.Println(string(b))

	fmt.Println(base64.StdEncoding.EncodeToString(b))
	return true
}
func containsInvalidChar(s string) bool {
	for _, r := range s {
		if r == '�' || !unicode.IsPrint(r) {
			return true
		}
	}
	return false
}
func isBase64111(s string) bool {
	if len(s) < 3 {
		return false
	}
	lastThree := s[len(s)-3:]
	fmt.Println(lastThree)
	if lastThree == "|^|" {
		return true
	}
	return false
}
func Base64(str string) bool {
	lens := len(str)

	if lens == 0 {
		return true
	}
	//长度必须是4的倍数
	if lens%4 != 0 || lens%3 != 0 {
		return false
	}
	s, err := base64.StdEncoding.DecodeString(str)
	if err != nil {
		return false
	}
	fmt.Println(string(s))
	for i := 0; i < lens; i++ {
		if !isValidChar(rune(str[i])) {
			return false
		}
	}
	return true
}

var (
	mu          sync.Mutex   // 写锁
	regexpCache atomic.Value // 原子缓存 使用场景 读多写少的情况
)

type expMap map[string]*regexp.Regexp

func GetRegexp(pattern string) (*regexp.Regexp, error) {
	mu.Lock()
	exp := regexpCache.Load().(expMap)[pattern]
	mu.Unlock()
	if exp != nil {
		return exp, nil
	}
	return storeExp(pattern)
}
func storeExp(pattern string) (*regexp.Regexp, error) {
	// 不存在缓存,编译正则然后写入map缓存
	mu.Lock()         // 加锁
	defer mu.Unlock() //退出时释放锁
	exp, err := regexp.Compile(pattern)
	if err != nil {
		return nil, fmt.Errorf(`regexp.Compile failed for pattern "%s" errors: %v`, pattern, err)
	}
	m1 := regexpCache.Load().(expMap) // 加载旧的值
	m1[pattern] = exp
	regexpCache.Store(m1) // 原子操作

	return exp, nil
}
func JudgeBase641(str string) bool {
	// 先断言字符串的长度是否符合base64规范, 即必须是4的倍数; 把这个放在开始,因为这个判断的时间复杂度最低
	if len(str) < 4 || len(str)%4 != 0 {
		return false
	}
	// 在用正则来判断 字符串的规则是否符合
	// 纯数字 这个是一个特例,他不是base64但是 某些情况下可以通过base64编码和解码 这里将他们全部视为非base64字符
	re, _ := GetRegexp(`^\d+$`)
	if re.MatchString(str) {
		return false
	}
	// 正则后向非断言  (?!\d+$) 断言后面非连续的纯数字
	// 判断字符串是否符合base64的编码格式 即是由64个字符和垫字符组成
	re, _ = GetRegexp(`^([A-Za-z0-9+/]{4})*([A-Za-z0-9+/]{4}|[A-Za-z0-9+/]{3}=|[A-Za-z0-9+/]{2}==)$`)
	matched := re.MatchString(str)
	if !matched {
		return false
	}
	// 在使用自身带的解码和转码 在查看他么的值是否相等,如果相等说明是base64 否则不是
	deStr, err := base64.StdEncoding.DecodeString(str)
	if err != nil { // 无法解码,肯定不是base64
		return false
	}
	bs64Str := base64.StdEncoding.EncodeToString(deStr)
	//如果解码后再转码和原来的字符一样说明是base64 否则不是
	return str == bs64Str
}
func isValidChar(r rune) bool {
	return (r >= 'A' && r <= 'Z') ||
		(r >= 'a' && r <= 'z') ||
		(r >= '0' && r <= '9') ||
		r == '+' || r == '/' || r == '='
}
func IsBase64(str string) bool {
	lens := len(str)
	fmt.Println(lens % 4)
	//长度必须是4的倍数
	if lens%4 != 0 {
		return false
	}

	_, err := base64.StdEncoding.DecodeString(str)
	if err != nil {
		fmt.Println(1)
		return false
	}
	if str[lens-1] != '=' {
		return false
	}
	for i := 0; i < lens; i++ {
		if str[i] > 255 {
			return false
		}
	}
	return true
}

func JudgeBase64(str string) bool {
	pattern := "^([A-Za-z0-9+/]{4})*([A-Za-z0-9+/]{4}|[A-Za-z0-9+/]{3}=|[A-Za-z0-9+/]{2}==)$"
	matched, err := regexp.MatchString(pattern, str)
	if err != nil {
		return false
	}
	if !(len(str)%4 == 0 && matched) {
		return false
	}
	unCodeStr, err := base64.StdEncoding.DecodeString(str)
	if err != nil {
		return false
	}
	tranStr := base64.StdEncoding.EncodeToString(unCodeStr)
	//return str==base64.StdEncoding.EncodeToString(unCodeStr)
	if str == tranStr {
		return true
	}
	return false
}
func isBase64(s string) bool {
	b, err := base64.StdEncoding.DecodeString(s)
	fmt.Println(string(b))
	if s == string(b) && err == nil {
		return true
	}
	return false
}
func getCurrentAbPath() string {
	dir := getCurrentAbPathByExecutable()
	tmpDir, _ := filepath.EvalSymlinks(os.TempDir())
	if strings.Contains(dir, tmpDir) {
		return getCurrentAbPathByCaller()
	}
	return dir
}

// 获取当前执行文件绝对路径
func getCurrentAbPathByExecutable() string {
	exePath, err := os.Executable()
	if err != nil {
		log.Fatal(err)
	}
	res, _ := filepath.EvalSymlinks(filepath.Dir(exePath))
	return res
}

// 获取当前执行文件绝对路径（go run）
func getCurrentAbPathByCaller() string {
	var abPath string
	_, filename, _, ok := runtime.Caller(0)
	if ok {
		abPath = path.Dir(filename)
	}
	return abPath
}
func TestF(t *testing.T) {
	userModel := new(model.SsUsersModel)
	encrypted, err := base64.StdEncoding.DecodeString("GHGE1VyTOqSBShRkNGP3Q5OPJsArmOAIgPOhVl+69B8=")
	if err != nil {
		fmt.Println(1)
	}
	passWord := string(common.AesDecryptECB(encrypted, []byte("1234567890123456")))
	//	fmt.Println(passWord == "11111ajajajajjajdgggd")
	err = userModel.Login("yangt", passWord)
	fmt.Println(err)
	//decrypted := "DJNS70A/kUNq4iqlfMY0RQ=="

	// 使用加密安全的随机数生成器来填充密钥切片

}
func TestFile(t *testing.T) {

	js := `{
        "- !SINGLE": [
            {
                "tables": [
                    "*.*"
                ]
            },
            {
                "encryptors": {
                    "aes_encryptor_1": {
                        "props": {
                            "aes-key-value": "9Nft9B1sMoIbyNfu",
                            "key-id": 1
                        },
                        "type": "AES"
                    },
                    "aes_encryptor_5": {
                        "props": {
                            "aes-key-value": "Syj5FdhGSLSPmIHE",
                            "key-id": 5
                        },
                        "type": "AES_LIKE"
                    },
                    "like_encrypto_5": {
                        "props": {
                            "aes-key-value": "Syj5FdhGSLSPmIHE"
                        },
                        "type": "AES.ENCRYPT.LIKE.FIXTURE"
                    },
                    "rc4_encryptor_4": {
                        "props": {
                            "key-id": 4,
                            "rc4-key-value": "H2nMYSPiKc4MB6W8"
                        },
                        "type": "RC4"
                    },
                    "sm4_encryptor_2": {
                        "props": {
                            "key-id": 2,
                            "sm4-iv": "mFBSfSgz1RvLyAAH",
                            "sm4-key": "mFBSfSgz1RvLyAAH",
                            "sm4-mode": "CBC",
                            "sm4-padding": "PKCS5Padding"
                        },
                        "type": "SM4"
                    },
                    "sm4_encryptor_3": {
                        "props": {
                            "key-id": 3,
                            "sm4-iv": "bqGKPMTCUYcta7Dm",
                            "sm4-key": "bqGKPMTCUYcta7Dm",
                            "sm4-mode": "ECB",
                            "sm4-padding": "PKCS7Padding"
                        },
                        "type": "SM4-A"
                    }
                },
                "tables": {
                    "ad_mgr": {
                        "columns": {
                            "link": {
                                "cipher": {
                                    "encryptorName": "aes_encryptor_1",
                                    "name": "link"
                                }
                            }
                        }
                    }
                }
            }
        ]
    }`

	var j any

	err := json.Unmarshal([]byte(js), &j)
	fmt.Println(err)
	fmt.Println(j)

	dataEncrypt, errEncrypt := yaml.Marshal(&j)

	if errEncrypt != nil {
		log.Fatalf("error: %v", err)
	}

	filenameEncrypt := "config.yaml"
	errEncrypt = os.WriteFile(filenameEncrypt, dataEncrypt, 0644)
	if errEncrypt != nil {
		log.Fatalf("error: %v", err)
	}
	err = insertLineBeforeString("config.yaml", "encryptors:", "    - !ENCRYPT", map[string]string{"'- !SINGLE':": "- !SINGLE", "- tables:": "tables:"})

}

func insertLineAfterString(filename, searchString, insertString string) error {
	// 读取文件内容
	data, err := ioutil.ReadFile(filename)
	if err != nil {
		return err
	}

	// 将文件内容转换为字符串切片，以便逐行处理
	lines := strings.Split(string(data), "\n")

	// 查找指定字符串的行号
	lineNumber := -1
	for i, line := range lines {

		if strings.Contains(line, searchString) {
			lineNumber = i
			//break
		}
	}

	// 如果找到了指定字符串，则在其后插入新行
	if lineNumber >= 0 && lines[lineNumber+1] != insertString {
		lines[lineNumber+1] = "      tables:"
		lines = append(lines[:lineNumber+1], append([]string{insertString}, lines[lineNumber+1:]...)...)
	} else {
		return fmt.Errorf("string %s not found in file", searchString)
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
func insertLineBeforeString(filename, searchString, insertString string, replaceMap map[string]string) error {
	// 读取文件内容
	data, err := ioutil.ReadFile(filename)
	if err != nil {
		return err
	}

	// 将文件内容转换为字符串切片，以便逐行处理
	lines := strings.Split(string(data), "\n")

	// 查找指定字符串的行号
	lineNumber := -1
	for i, line := range lines {
		for k, v := range replaceMap {
			if strings.Contains(line, k) {
				lines[i] = v
			}
		}
		if strings.Contains(line, searchString) {
			lineNumber = i
			//break
		}
	}

	// 如果找到了指定字符串，则在其后插入新行
	if lineNumber >= 0 && lines[lineNumber-1] != insertString {
		lines[lineNumber] = "      encryptors:"
		lines = append(lines[:lineNumber], append([]string{insertString}, lines[lineNumber:]...)...)
	} else {
		return fmt.Errorf("string %s not found in file", searchString)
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
