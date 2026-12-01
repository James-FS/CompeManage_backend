package main

import (
	"CompeManage_backend/config"
	"CompeManage_backend/database"
	"CompeManage_backend/datasource"
	"CompeManage_backend/logger"
	"CompeManage_backend/middleware"
	"CompeManage_backend/routes"
	"CompeManage_backend/utils"
	"context"
	"log"
	"os"
	"time"

	"github.com/gin-contrib/pprof"
	"github.com/gin-gonic/gin"
	"github.com/joho/godotenv"
)

func main() {
	// 加载环境变量
	if err := godotenv.Load(); err != nil {
		log.Println("提示：未找到.env文件，将使用默认配置")
	}

	// 初始化配置
	config.Init()
	logger.SetupLogger()
	if len(os.Args) == 2 && os.Args[1] == "migrate-award-proof-url" {
		database.InitWithoutMigrate()
		if err := database.MigrateAwardProofURL(database.GetDB()); err != nil {
			log.Fatalf("迁移获奖证明链接字段失败：%v", err)
		}
		log.Println("已确认 awards.proof_url 为 TEXT")
		return
	}
	// 连接数据库
	database.Init()
	database.InitData()
	if err := database.InstallCacheInvalidationOutbox(database.GetDB()); err != nil {
		log.Fatalf("初始化缓存失效队列失败：%v", err)
	}
	// 连接redis
	middleware.InitRedis()
	defer middleware.CloseRedis()
	defer middleware.StartCacheInvalidationWorker(database.GetDB(), time.Second)()
	// 创建Gin引擎（开发环境用gin.Default，生产可改为gin.ReleaseMode）
	r := gin.Default()
	if config.GetEnvironment() != "prod" {
		pprof.Register(r)
	} else {
		log.Println("生产环境未注册 pprof 调试接口")
	}
	// 注册中间件（跨域优先）
	r.Use(middleware.CORS())

	// 注册路由
	routes.SetupRoutes(r)
	defer utils.StartCompStatusScheduler(5*time.Minute, func() {
		middleware.InvalidateCaches(context.Background(), middleware.CompetitionListCache, middleware.DashboardCache)
	})()
	datasource.StartScheduler(6 * time.Hour)      // 每6小时全量同步本科生数据
	datasource.StartStaffScheduler(6 * time.Hour) // 每6小时全量同步教职工数据
	// 研究生数据暂停同步(2026-09-12):如需恢复,取消下一行注释即可
	// datasource.StartPostgradScheduler(6 * time.Hour) // 每6小时全量同步研究生数据
	datasource.StartCollegeScheduler(6 * time.Hour)    // 每6小时全量同步组织机构数据
	datasource.StartDepartmentScheduler(6 * time.Hour) // 每6小时全量同步部门数据
	// 启动服务
	port := config.GetString("server.port")
	log.Printf("服务器启动：http://localhost:%s", port)
	if err := r.Run(":" + port); err != nil {
		log.Fatalf("服务器启动失败：%v", err)
	}
}
