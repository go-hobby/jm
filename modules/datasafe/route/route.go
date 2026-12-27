package route

import (
	"data-safe/app/controllers/api"
	"data-safe/app/middleware/authorization"
	"data-safe/app/middleware/cors"
	"embed"
	"fmt"
	"github.com/gin-contrib/pprof"
	"github.com/gin-gonic/gin"
	"io/fs"
	"net/http"
	"os"
	"runtime"
	"strconv"
	"strings"
)

// 该路由主要设置 后台管理系统等后端应用路由
/*
假设vue/react项目输出文件夹名字为dist，拷贝到该go文件所在目录下
注意"dist"前后不能有 /
r.Use(ServerStatic("dist", dist))
*/
func ServerStatic(prefix string, embedFs embed.FS) gin.HandlerFunc {
	return func(ctx *gin.Context) {
		// 去掉前缀
		fsys, err := fs.Sub(embedFs, prefix)
		if err != nil {
			panic(err)
		}
		fs2 := http.FS(fsys)
		f, err := fs2.Open(ctx.Request.URL.Path)
		if err != nil {
			// 判断文件不存在，退出交给其他路由函数
			ctx.Next()
			return
		}
		defer f.Close()
		requestPath := ctx.Request.URL.Path
		if requestPath == "/" || strings.EqualFold(requestPath, "/index.html") {
			ctx.Header("Cache-Control", "no-store, no-cache, must-revalidate")
			ctx.Header("Pragma", "no-cache")
		} else if strings.HasPrefix(requestPath, "/assets/") {
			ctx.Header("Cache-Control", "public, max-age=31536000, immutable")
		}
		http.FileServer(fs2).ServeHTTP(ctx.Writer, ctx.Request)
		ctx.Abort()
	}
}

func InitApiRouter(dist embed.FS) *gin.Engine {
	return InitApiRouterWithPrefix(dist, "spa")
}

// InitApiRouterWithPrefix allows the unified jm binary to embed the DataSafe
// SPA under the repository layout while preserving the standalone wrapper.
func InitApiRouterWithPrefix(dist embed.FS, staticPrefix string) *gin.Engine {
	var router *gin.Engine

	gin.SetMode(gin.ReleaseMode)
	router = gin.New()

	// 设置日志模式为silent来关闭日志
	router.Use(gin.Recovery())
	router.Static("/static", "/tmp")
	router.Use(ServerStatic(staticPrefix, dist))
	// 可以继续为其他资源文件夹添加Static路由
	if pprofEnabled() {
		configurePprofProfiles()
		pprof.Register(router)
	}
	router.Use(cors.Next())

	/*router.GET("/", func(context *gin.Context) {
		context.String(http.StatusOK, "HelloWorld,这是后端模块")
	})*/

	router.POST("/", func(c *gin.Context) {
		formData := make(map[string]any)
		formData["typ"] = c.PostForm("type")
		formData["databaseName"] = c.PostForm("databaseName")
		formData["schemaName"] = c.PostForm("schemaName")
		formData["tableName"] = c.PostForm("tableName")
		formData["logicColumnName"] = c.PostForm("logicColumnName")
		fmt.Println(formData)
		// 输出获取到的表单参数
		c.JSON(http.StatusOK, formData)
	})

	//  创建一个后端接口路由组
	admin := router.Group("/admin/")
	Machine := new(api.Machine)
	/*admin.GET("qrcode", Machine.Qrcode)
	admin.POST("license", Machine.LicenseValidation)*/
	/*admin.GET("license", Machine.License)*/
	Users := new(api.Users)
	admin.POST("logout", Users.Logout)
	noAuth := admin.Group("users/")
	{
		noAuth.POST("login", Users.Login)

	}
	backend := admin.Group("")
	license := admin.Group("").Use(authorization.CheckTokenAuth())
	license.GET("license", Machine.License)
	license.GET("qrcode", Machine.Qrcode)
	license.POST("license", Machine.LicenseValidation)
	backend.Use(authorization.LicenseAuth())
	{
		// Generated proxy YAML for Go/Java runtime nodes. Authenticated by a
		// dedicated service token instead of a management user JWT.
		ProxyConfig := new(api.ProxyConfig)
		backend.GET("proxy/config", ProxyConfig.Snapshot)

		//backend.POST("license", Machine.LicenseValidation)
		Report := new(api.Report)
		backend.POST("report", Report.Report)

		// 【需要token】中间件验证的路由
		auth := backend.Use(authorization.CheckTokenAuth())
		{
			auth.PUT("changePassword", Users.ChangePassword)
			auth.POST("users", Users.Add)
			auth.PUT("users", Users.Edit)
			auth.DELETE("users", Users.Del)
			auth.GET("users", Users.List)

			//系统概况
			Dashboard := new(api.Dashboard)
			auth.GET("dashboard", Dashboard.Summary)
			SQLAudit := new(api.SQLAudit)
			auth.GET("sqlAudit", SQLAudit.List)
			auth.POST("sqlAudit/exec", SQLAudit.Exec)

			//数据源
			DataSource := new(api.DataSource)
			auth.GET("dataSource", DataSource.List)
			auth.GET("dataSource/select", DataSource.List)
			auth.POST("dataSource", DataSource.Add)
			auth.DELETE("dataSource", DataSource.Del)
			auth.PUT("dataSource", DataSource.Edit)
			auth.POST("dataSource/test", DataSource.Test)

			auth.GET("tables", DataSource.Tables)
			auth.GET("tableStructure", DataSource.TableStructure)

			//算法字典
			Algorithm := new(api.Algorithm)
			auth.GET("algorithm", Algorithm.List)
			auth.GET("algorithm/select", Algorithm.Select)
			auth.POST("algorithm", Algorithm.Add)
			auth.DELETE("algorithm", Algorithm.Del)
			auth.PUT("algorithm", Algorithm.Edit)

			// 加密策略
			Strategy := new(api.Strategy)
			auth.GET("strategy", Strategy.List)
			auth.POST("strategy", Strategy.Add)
			auth.DELETE("strategy", Strategy.Del)
			auth.PUT("strategy", Strategy.Edit)

			//解密任务
			Task := new(api.Task)
			auth.GET("task", Task.List)
			auth.POST("task", Task.Add)
			auth.DELETE("task", Task.Del)
			//auth.PUT("task", Task.Edit)
			auth.GET("task/details", Task.Details)
			auth.GET("task/progress", Task.Progress)
			auth.POST("task/exec", Task.Exec)

			//源数据定时备份
			Backup := new(api.Backup)
			auth.GET("backup", Backup.List)
			auth.PUT("backup/schedule", Backup.SaveSchedule)
			auth.POST("backup/run", Backup.Run)
			auth.POST("backup/restore", Backup.Restore)
			auth.DELETE("backup", Backup.Delete)

			//应用
			ShardingSphere := new(api.ShardingSphere)
			auth.GET("sphere", ShardingSphere.List)
			auth.POST("sphere", ShardingSphere.Add)
			auth.DELETE("sphere", ShardingSphere.Del)
			auth.PUT("sphere", ShardingSphere.Edit)

			Restart := new(api.Restart)
			auth.GET("restart", Restart.Restart)
			auth.GET("apply", Restart.Apply)
			auth.GET("status", Restart.Status)

			ProxySetting := new(api.ProxySetting)
			auth.GET("proxy-settings", ProxySetting.Get)
			auth.PUT("proxy-settings", ProxySetting.Save)
			auth.POST("service/restart", ProxySetting.RestartProcess)
			TLS := new(api.TLS)
			auth.GET("tls", TLS.Overview)
			auth.POST("tls/certificates", TLS.CreateCertificate)
			auth.PUT("tls/settings", TLS.SaveSettings)
			auth.DELETE("tls/certificates", TLS.DeleteCertificate)
			auth.GET("tls/certificates/detail", TLS.CertificateDetail)

			Role := new(api.Role)
			auth.GET("role", Role.List)
			auth.GET("role/details", Role.Details)
			auth.GET("role/select", Role.Select)
			auth.POST("role", Role.Add)
			auth.PUT("role", Role.Edit)
			auth.DELETE("role", Role.Del)
			auth.GET("menu", Role.Menu)

			auth.GET("machine", Machine.MachineId)
			//auth.GET("license", Machine.License)
			//auth.POST("license", Machine.LicenseValidation)
			//	auth.GET("qrcode", Machine.Qrcode)

		}
	}
	return router
}

func pprofEnabled() bool {
	value := strings.TrimSpace(os.Getenv("JM_ENABLE_PPROF"))
	if value == "" {
		value = strings.TrimSpace(os.Getenv("DATASAFE_ENABLE_PPROF"))
	}
	enabled, err := strconv.ParseBool(value)
	return err == nil && enabled
}

// configurePprofProfiles is opt-in together with JM_ENABLE_PPROF. Mutex and
// block profiling add runtime overhead, so rates stay zero unless explicitly
// requested for an isolated profiling session.
func configurePprofProfiles() {
	if value := strings.TrimSpace(os.Getenv("JM_PPROF_MUTEX_FRACTION")); value != "" {
		if fraction, err := strconv.Atoi(value); err == nil && fraction >= 0 {
			runtime.SetMutexProfileFraction(fraction)
		}
	}
	if value := strings.TrimSpace(os.Getenv("JM_PPROF_BLOCK_RATE")); value != "" {
		if rate, err := strconv.Atoi(value); err == nil && rate >= 0 {
			runtime.SetBlockProfileRate(rate)
		}
	}
}
