package consts

// 这里定义的常量，一般是具有错误代码+错误说明组成，一般用于接口返回
const (
	ValidatorParamsCheckFailCode int    = 400300
	ValidatorParamsCheckFailMsg  string = "参数校验失败"

	//服务器代码发生错误
	ServerOccurredErrorCode int    = 500100
	ServerOccurredErrorMsg  string = "服务器内部发生代码执行错误, "

	// token相关
	JwtTokenOK            int    = 200100                      //token有效
	JwtTokenInvalid       int    = 400100                      //无效的token
	JwtTokenExpired       int    = 400101                      //过期的token
	JwtTokenFormatErrCode int    = 400102                      //提交的 token 格式错误
	JwtTokenFormatErrMsg  string = "提交的 token 格式错误"            //提交的 token 格式错误
	JwtTokenMustValid     string = "token为必填项,请在请求header部分提交!" //提交的 token 格式错误

	LicenseFailCode int = 400401
	AuthFailCode    int = 400402
	// CURD 常用业务状态码
	CurdStatusOkCode         int    = 200
	CurdStatusOkMsg          string = "Success"
	CurdCreatFailCode        int    = 400200
	CurdCreatFailMsg         string = "新增失败"
	CurdUpdateFailCode       int    = 400201
	CurdUpdateFailMsg        string = "更新失败"
	CurdDeleteFailCode       int    = 400202
	CurdDeleteFailMsg        string = "删除失败"
	CurdSelectFailCode       int    = 400203
	CurdSelectFailMsg        string = "查询无数据"
	CurdRegisterFailCode     int    = 400204
	CurdRegisterFailMsg      string = "注册失败"
	CurdLoginFailCode        int    = 400205
	CurdLoginFailMsg         string = "登录失败"
	CurdRefreshTokenFailCode int    = 400206
	CurdRefreshTokenFailMsg  string = "刷新Token失败"

	CurdLoginUsernameFailCode int    = 400207
	CurdLoginUsernameFailMsg  string = "登录账号或密码错误"

	CurdUsernameDisabledCode     int    = 400208
	CurdLoginUsernameDisabledMsg string = "登录禁用"
)
