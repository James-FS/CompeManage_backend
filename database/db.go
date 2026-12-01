package database

import (
	"CompeManage_backend/config"
	"CompeManage_backend/models"
	"fmt"
	"log"

	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

var DB *gorm.DB // 全局DB实例

// Init 初始化数据库连接
func Init() {
	initDatabase(true)
	// P0-4：启动时幂等创建 user_roles.user_id 唯一索引（数据库层单角色兜底）。
	// 必须在 AutoMigrate 之后调用——user_roles 表由 User.Roles 的 many2many 在迁移时创建。
	// 失败不阻断启动（如库中已有脏数据），但需记录并提示用迁移工具清理。
	if err := EnsureUserRoleUniqueIndex(); err != nil {
		log.Printf("创建 user_roles 唯一索引失败（如存在多角色脏数据请先运行 user_role_migrate 清理）: %v", err)
	}
	go prepareUserListIndexes(DB)
}

// InitWithoutMigrate 仅建立数据库连接，供 dry-run/verify 等迁移工具使用，
// 避免只读检查在启动时被 AutoMigrate 意外改变数据库结构。
func InitWithoutMigrate() {
	initDatabase(false)
}

func initDatabase(runAutoMigrate bool) {
	// 拼接DSN（MySQL连接字符串）
	c := config.AppConfig.Database

	// 调试打印：确认拿到的数据是否正确
	fmt.Printf("[DEBUG] 数据库配置: 用户=%s, 密码=%s, 地址=%s:%d, 库名=%s\n",
		c.User, "******", c.Host, c.Port, c.Dbname)

	// 拼接DSN
	dsn := fmt.Sprintf("%s:%s@tcp(%s:%d)/%s?charset=utf8mb4&parseTime=True&loc=Local&allowNativePasswords=true",
		c.User, c.Password, c.Host, c.Port, c.Dbname,
	)

	// 连接数据库
	var err error
	logMode := logger.Info
	if config.GetEnvironment() == "prod" {
		// Production keeps errors and slow queries while suppressing normal SQL.
		logMode = logger.Warn
	}
	DB, err = gorm.Open(mysql.Open(dsn), &gorm.Config{
		Logger: logger.Default.LogMode(logMode),
	})
	if err != nil {
		log.Fatalf("数据库连接失败：%v", err)
	}

	// 连接池调优 - 支持更高并发
	sqlDB, _ := DB.DB()
	sqlDB.SetMaxIdleConns(50)  // 增大空闲连接
	sqlDB.SetMaxOpenConns(300) // 增大最大打开连接
	log.Println("数据库连接成功")

	if runAutoMigrate {
		// 自动迁移数据库表
		autoMigrate()
	}
}

func autoMigrate() {
	// 禁用外键检查，避免迁移时的外键约束问题
	DB.Exec("SET FOREIGN_KEY_CHECKS=0")

	// 文件去重需要按“哈希 + 业务类型”唯一；移除旧的全局哈希唯一索引。
	for _, indexName := range []string{"idx_file_records_file_hash", "uni_file_records_file_hash"} {
		if DB.Migrator().HasIndex(&models.FileRecord{}, indexName) {
			if err := DB.Migrator().DropIndex(&models.FileRecord{}, indexName); err != nil {
				log.Fatalf("删除旧文件哈希索引失败：%v", err)
			}
		}
	}

	err := DB.AutoMigrate(
		// 在此处添加需要自动迁移的模型
		// 例如：&moder.User{},
		&models.User{},
		&models.Role{},
		&models.PermissionDefaultsMigration{},
		&models.CacheInvalidationEvent{},
		&models.Permission{},
		&models.College{},
		&models.Department{},
		&models.CompDirectory{},
		&models.CompetitionYear{},
		&models.CompDetail{},
		&models.Register{},
		&models.RegMember{},
		&models.Notice{},
		&models.CompDeclaration{},
		&models.Award{},
		&models.AwardMember{},
		&models.AwardAdvisor{},
		&models.AwardChange{},
		&models.AwardImportSetting{},
		&models.Summary{},
		&models.FileRecord{},
		&models.ReviewTask{},
		&models.ReviewRecord{},
		&models.UserRoleAudit{},
	)

	// 重新启用外键检查
	DB.Exec("SET FOREIGN_KEY_CHECKS=1")

	if err != nil {
		log.Fatalf("数据库自动迁移失败：%v", err)
	}
	log.Println("数据库自动迁移成功")
	if err := BackfillCompetitionProjectSources(DB); err != nil {
		log.Fatalf("赛事项目来源兼容迁移失败: %v", err)
	}
	// 包括可恢复的软删除赛事；重复启动不会重复创建目录。
	if err := DB.Exec(`INSERT IGNORE INTO competition_years (year)
		SELECT DISTINCT year FROM comp_directories WHERE year > 0`).Error; err != nil {
		log.Fatalf("年度目录兼容迁移失败: %v", err)
	}
	if err := BackfillAwardMembers(DB); err != nil {
		log.Fatalf("获奖数据兼容迁移失败: %v", err)
	}
	if err := BackfillAwardAdvisors(DB); err != nil {
		log.Fatalf("指导教师关联迁移失败: %v", err)
	}
}

// GetDB 获取DB实例（方便其他模块调用）
func GetDB() *gorm.DB {
	return DB
}
