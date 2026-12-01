package database

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"CompeManage_backend/config"
	"CompeManage_backend/models"

	gosql "github.com/go-sql-driver/mysql"
	"github.com/joho/godotenv"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

// 隔离 MySQL 集成套件（与 controllers 的 COMPE_AWARD_MYSQL_TEST 约定一致）：
// COMPE_AWARD_MYSQL_TEST=1 go test ./database/ -run MySQL -v
func newSeedMySQLTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	if os.Getenv("COMPE_AWARD_MYSQL_TEST") != "1" {
		t.Skip("set COMPE_AWARD_MYSQL_TEST=1 for isolated MySQL integration")
	}
	originalDB, originalConfig := DB, *config.AppConfig
	wd, err := os.Getwd()
	require.NoError(t, err)
	root := filepath.Dir(wd)
	require.NoError(t, os.Chdir(root))
	_ = godotenv.Load()
	config.Init()
	require.NoError(t, os.Chdir(wd))
	t.Cleanup(func() { DB = originalDB; *config.AppConfig = originalConfig })

	cfg := config.AppConfig.Database
	dsn := gosql.NewConfig()
	dsn.User = cfg.User
	dsn.Passwd = cfg.Password
	dsn.Net = "tcp"
	dsn.Addr = fmt.Sprintf("%s:%d", cfg.Host, cfg.Port)
	if override := os.Getenv("COMPE_AWARD_MYSQL_DSN"); override != "" {
		dsn, err = gosql.ParseDSN(override)
		require.NoError(t, err)
	}
	dsn.ParseTime = true
	dsn.Loc = time.Local
	admin, err := gorm.Open(mysql.Open(dsn.FormatDSN()), &gorm.Config{Logger: gormlogger.Default.LogMode(gormlogger.Silent)})
	require.NoError(t, err)
	name := fmt.Sprintf("compe_seed_test_%d", time.Now().UnixNano())
	require.NoError(t, admin.Exec("CREATE DATABASE `"+name+"` CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci").Error)
	t.Cleanup(func() {
		require.NoError(t, admin.Exec("DROP DATABASE `"+name+"`").Error)
		sqlDB, _ := admin.DB()
		_ = sqlDB.Close()
	})
	dsn.DBName = name
	db, err := gorm.Open(mysql.Open(dsn.FormatDSN()), &gorm.Config{Logger: gormlogger.Default.LogMode(gormlogger.Silent)})
	require.NoError(t, err)
	t.Cleanup(func() { sqlDB, _ := db.DB(); _ = sqlDB.Close() })
	DB = db
	require.NoError(t, db.Exec("SET FOREIGN_KEY_CHECKS=0").Error)
	require.NoError(t, db.AutoMigrate(
		&models.User{}, &models.Role{}, &models.Permission{}, &models.UserRole{}, &models.College{}, &models.PermissionDefaultsMigration{},
		&models.CompDirectory{}, &models.CompDetail{}, // 迁移决策需要查"是否管理赛事"
	))
	require.NoError(t, db.Exec("SET FOREIGN_KEY_CHECKS=1").Error)
	return db
}

// InitData：空库全量种子 + 二次幂等
func TestInitDataMySQL_FreshSeedThenIdempotent(t *testing.T) {
	db := newSeedMySQLTestDB(t)

	InitData() // 空库 → 全量种子

	var validColleges int64
	require.NoError(t, db.Model(&models.College{}).Where("is_valid = ?", true).Count(&validColleges).Error)
	require.EqualValues(t, 10, validColleges)

	var roleCount int64
	db.Model(&models.Role{}).Count(&roleCount)
	require.EqualValues(t, 7, roleCount)

	var permCount int64
	db.Model(&models.Permission{}).Count(&permCount)
	require.Greater(t, permCount, int64(20))

	var userCount int64
	require.NoError(t, db.Unscoped().Model(&models.User{}).Count(&userCount).Error)
	require.Zero(t, userCount)

	var linkCount int64
	require.NoError(t, db.Table("user_roles").Count(&linkCount).Error)
	require.Zero(t, linkCount)

	// 用户表仍为空，重启时也应进入权限补齐流程。
	InitData()

	var userCount2 int64
	require.NoError(t, db.Unscoped().Model(&models.User{}).Count(&userCount2).Error)
	require.Zero(t, userCount2)

	var permCount2 int64
	db.Model(&models.Permission{}).Count(&permCount2)
	require.GreaterOrEqual(t, permCount2, permCount, "ensure* 最多补齐缺失权限，不应减少")

	// 角色授权仍然存在
	var schoolAdmin models.Role
	require.NoError(t, db.Where("role_code = ?", "school_admin").First(&schoolAdmin).Error)
	var granted int64
	db.Table("role_permissions").Where("role_id = ?", schoolAdmin.ID).Count(&granted)
	require.Greater(t, granted, int64(5))

	deletedStudent := models.User{Username: "900006", Realname: "历史测试账号", IdentityType: "student"}
	require.NoError(t, db.Create(&deletedStudent).Error)
	require.NoError(t, db.Delete(&deletedStudent).Error)
	InitData()
	var archived models.User
	require.NoError(t, db.Unscoped().First(&archived, deletedStudent.ID).Error)
	require.True(t, archived.DeletedAt.Valid)
}

func TestInitDataMySQL_PreservesDisabledCollege(t *testing.T) {
	db := newSeedMySQLTestDB(t)
	college := models.College{ID: 2, Name: "数学学院", IsValid: false}
	require.NoError(t, db.Create(&college).Error)

	InitData()

	require.NoError(t, db.First(&college, college.ID).Error)
	require.False(t, college.IsValid)
}

// 用户角色迁移：异常数据 → 报告 → 迁移 → 校验
func TestUserRoleMigrationMySQL_FullCycle(t *testing.T) {
	db := newSeedMySQLTestDB(t)
	InitData()

	var studentRole, teacherRole, collegeAdminRole models.Role
	require.NoError(t, db.Where("role_code = ?", "student").First(&studentRole).Error)
	require.NoError(t, db.Where("role_code = ?", "teacher").First(&teacherRole).Error)
	require.NoError(t, db.Where("role_code = ?", "college_admin").First(&collegeAdminRole).Error)

	// 改造为 legacy 形态：id 自增主键、user_id 无唯一约束（多角色脏数据的前提）
	// 新模型把 user_id 建成自增主键；legacy 形态是独立自增 id + user_id 无约束
	require.NoError(t, db.Exec("ALTER TABLE user_roles MODIFY user_id BIGINT UNSIGNED NOT NULL").Error)
	require.NoError(t, db.Exec("ALTER TABLE user_roles DROP PRIMARY KEY").Error)
	require.NoError(t, db.Exec("ALTER TABLE user_roles ADD COLUMN id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY FIRST").Error)

	// 异常 1：多角色用户
	multi := models.User{Username: "800001", Realname: "多角色", IdentityType: "staff", College: "计算机科学与网络工程学院"}
	require.NoError(t, db.Create(&multi).Error)
	require.NoError(t, db.Create(&models.UserRole{UserID: multi.ID, RoleID: studentRole.ID}).Error)
	require.NoError(t, db.Create(&models.UserRole{UserID: multi.ID, RoleID: teacherRole.ID}).Error)

	// 异常 2：无角色用户（identity 已填，保持分类独立）
	noRole := models.User{Username: "800002", Realname: "无角色", IdentityType: "student", College: "计算机科学与网络工程学院"}
	require.NoError(t, db.Create(&noRole).Error)

	// 异常 3：缺 identity
	legacyTeacher := models.User{Username: "800004", Realname: "历史教师", Grade: "教职员工"}
	require.NoError(t, db.Create(&legacyTeacher).Error)
	require.NoError(t, db.Create(&models.UserRole{UserID: legacyTeacher.ID, RoleID: teacherRole.ID}).Error)

	// 异常 4：college_admin 无管理学院
	admin := models.User{Username: "800003", Realname: "院管", IdentityType: "staff", College: "计算机科学与网络工程学院"}
	require.NoError(t, db.Create(&admin).Error)
	require.NoError(t, db.Create(&models.UserRole{UserID: admin.ID, RoleID: collegeAdminRole.ID}).Error)

	report, err := BuildUserRoleMigrationReport()
	require.NoError(t, err)
	require.Equal(t, int64(4), report.TotalUsers)
	require.Len(t, report.MultiRoleUsers, 1)
	require.NotEmpty(t, report.MultiRoleUsers[0].SuggestedRole)
	require.Len(t, report.NoRoleUsers, 1)
	require.NotEmpty(t, report.MissingIdentityUsers)
	require.Len(t, report.CollegeAdminsWithoutScope, 1)
	require.False(t, report.UniqueConstraintAlreadyExist)

	after, err := ApplyUserRoleMigration("backup_migration_test")
	require.NoError(t, err, "迁移后一致性检查应全部通过")
	require.Empty(t, after.MultiRoleUsers)
	require.Empty(t, after.NoRoleUsers)
	require.Empty(t, after.MissingIdentityUsers)
	require.Empty(t, after.CollegeAdminsWithoutScope)
	require.Equal(t, "backup_migration_test", after.BackupTable)

	verified, err := VerifyUserRoleMigration()
	require.NoError(t, err)
	require.Empty(t, verified.MultiRoleUsers)

	// 多角色收敛为高优先级角色（staff → teacher）
	var links []models.UserRole
	require.NoError(t, db.Where("user_id = ?", multi.ID).Find(&links).Error)
	require.Len(t, links, 1)
	require.Equal(t, teacherRole.ID, links[0].RoleID)

	// 无角色用户补默认角色（student → student 角色）
	var noRoleLinks []models.UserRole
	require.NoError(t, db.Where("user_id = ?", noRole.ID).Find(&noRoleLinks).Error)
	require.Len(t, noRoleLinks, 1)

	// college_admin 补管理学院
	var fixedAdmin models.User
	require.NoError(t, db.First(&fixedAdmin, admin.ID).Error)
	require.NotNil(t, fixedAdmin.ManagedCollegeID)

	// 备份表存在
	var cnt int64
	require.NoError(t, db.Raw("SELECT COUNT(*) FROM information_schema.tables WHERE table_schema = DATABASE() AND table_name = 'backup_migration_test'").Scan(&cnt).Error)
	require.EqualValues(t, 1, cnt)
}

func TestInitDataMySQL_PreservesRolePermissionChanges(t *testing.T) {
	db := newSeedMySQLTestDB(t)
	InitData()

	var role models.Role
	require.NoError(t, db.Where("role_code = ?", "competition_manager").First(&role).Error)
	var permission models.Permission
	require.NoError(t, db.Where("code = ?", "award:audit").First(&permission).Error)
	link := db.Where("role_id = ? AND permission_id = ?", role.ID, permission.ID)
	require.EqualValues(t, 1, link.Delete(&models.RolePermission{}).RowsAffected)
	require.NoError(t, db.Model(&role).UpdateColumn("permission_version", gorm.Expr("permission_version + 1")).Error)
	require.NoError(t, db.First(&role, role.ID).Error)
	version := role.PermissionVersion

	InitData()
	var count int64
	require.NoError(t, db.Model(&models.RolePermission{}).
		Where("role_id = ? AND permission_id = ?", role.ID, permission.ID).Count(&count).Error)
	require.Zero(t, count)
	require.NoError(t, db.First(&role, role.ID).Error)
	require.Equal(t, version, role.PermissionVersion)
}

func TestCollegeAdvisorDefaultsUpgradesOnceMySQL(t *testing.T) {
	db := newSeedMySQLTestDB(t)
	InitData()
	var role models.Role
	require.NoError(t, db.Where("role_code = ?", "college_admin").First(&role).Error)
	var permission models.Permission
	require.NoError(t, db.Where("code = ?", "award:advisor:list").First(&permission).Error)
	// Recreate the state of an older installation with the permission definition but no default grant.
	require.NoError(t, db.Where("name = ?", "20261202_college_advisor_award_defaults").Delete(&models.PermissionDefaultsMigration{}).Error)
	removeGrant := func() {
		require.NoError(t, db.Where("role_id = ? AND permission_id = ?", role.ID, permission.ID).Delete(&models.RolePermission{}).Error)
	}
	countGrant := func() int64 {
		var count int64
		require.NoError(t, db.Model(&models.RolePermission{}).Where("role_id = ? AND permission_id = ?", role.ID, permission.ID).Count(&count).Error)
		return count
	}
	removeGrant()
	InitData()
	require.EqualValues(t, 1, countGrant())
	removeGrant()
	InitData()
	require.Zero(t, countGrant())
}

func TestCacheOutboxFollowsBusinessTransactionMySQL(t *testing.T) {
	db := newSeedMySQLTestDB(t)
	require.NoError(t, db.AutoMigrate(&models.Notice{}, &models.CacheInvalidationEvent{}))
	require.NoError(t, InstallCacheInvalidationOutbox(db))

	cancelled := errors.New("simulate transaction roll back")
	require.ErrorIs(t, db.Transaction(func(tx *gorm.DB) error {
		require.NoError(t, tx.Create(&models.Notice{Title: "rolled-back notice"}).Error)
		var count int64
		require.NoError(t, tx.Model(&models.CacheInvalidationEvent{}).Count(&count).Error)
		require.EqualValues(t, 1, count)
		return cancelled
	}), cancelled)
	var count int64
	require.NoError(t, db.Model(&models.CacheInvalidationEvent{}).Count(&count).Error)
	require.Zero(t, count)

	notice := models.Notice{Title: "committed notice"}
	require.NoError(t, db.Create(&notice).Error)
	require.NoError(t, db.Model(&notice).Update("status", 1).Error)
	require.NoError(t, db.Delete(&notice).Error)
	var events []models.CacheInvalidationEvent
	require.NoError(t, db.Find(&events).Error)
	require.Len(t, events, 3)
	for _, event := range events {
		require.Equal(t, models.NoticeListCache, event.Namespace)
	}
}
