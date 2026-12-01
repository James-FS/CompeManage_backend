package middleware

import (
	"CompeManage_backend/database"
	"CompeManage_backend/models"
	"CompeManage_backend/utils"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
)

// PermissionCacheTTL 是权限允许/拒绝判断在 Redis 中的最长缓存时间。
const PermissionCacheTTL = 5 * time.Minute

// AuthRequired 登录认证中间件
func AuthRequired() gin.HandlerFunc {
	return func(c *gin.Context) {
		// 读取Authorization头
		authHeader := c.GetHeader("Authorization")
		if authHeader == "" {
			utils.Unauthorized(c, "请先登录")
			c.Abort()
			return
		}

		// 解析Bearer Token
		tokenStr := strings.TrimPrefix(authHeader, "Bearer ")
		if tokenStr == authHeader {
			utils.Unauthorized(c, "Token格式错误")
			c.Abort()
			return
		}

		// 验证Token
		claims, err := utils.ParseToken(tokenStr)
		if err != nil {
			utils.Unauthorized(c, "Token无效或已过期")
			c.Abort()
			return
		}

		// 将用户ID存入上下文
		c.Set("user_id", claims.UserID)
		c.Set("username", claims.Username)

		// 从数据库加载实时角色和管理学院，后续业务范围判断不依赖 JWT 中的旧角色。
		var accessRows []struct {
			RoleID            uint
			PermissionVersion uint64
			RoleCode          string
			ManagedCollegeID  *uint
		}
		if err := database.DB.WithContext(c.Request.Context()).Table("users").
			Select("roles.id AS role_id, roles.permission_version, roles.role_code, users.managed_college_id").
			Joins("JOIN user_roles ON user_roles.user_id = users.id").
			Joins("JOIN roles ON roles.id = user_roles.role_id AND roles.delete_time IS NULL").
			Where("users.id = ? AND users.delete_time IS NULL", claims.UserID).
			Limit(2).Find(&accessRows).Error; err != nil {
			utils.InternalServerError(c, "加载用户角色失败", err)
			c.Abort()
			return
		}
		if len(accessRows) != 1 {
			utils.ErrorWithType(c, http.StatusForbidden, "user_role_invalid", "用户角色未配置或存在异常，请联系管理员")
			c.Abort()
			return
		}
		c.Set("role_code", accessRows[0].RoleCode)
		c.Set("role_id", accessRows[0].RoleID)
		c.Set("permission_version", accessRows[0].PermissionVersion)
		c.Set("managed_college_id", accessRows[0].ManagedCollegeID)
		c.Next()
	}
}

// RequirePermission 按当前数据库角色和权限版本校验，不读取旧的用户权限缓存。
func RequirePermission(permCode string) gin.HandlerFunc {
	return RequireAnyPermission(permCode)
}

// RequireAnyPermission checks endpoint permissions; handlers still enforce resource scope.
func RequireAnyPermission(permCodes ...string) gin.HandlerFunc {
	return func(c *gin.Context) {
		if _, exists := c.Get("user_id"); !exists {
			c.AbortWithStatusJSON(401, gin.H{"msg": "未登录"})
			return
		}
		roleID, _ := c.Get("role_id")
		version, _ := c.Get("permission_version")
		id, validID := roleID.(uint)
		_, validVersion := version.(uint64)
		if !validID || id == 0 || !validVersion {
			c.AbortWithStatusJSON(403, gin.H{"msg": "角色信息无效，禁止访问"})
			return
		}
		codes, err := UserPermissionCodes(c)
		if err != nil {
			c.AbortWithStatusJSON(500, gin.H{"code": 500, "msg": "权限验证服务异常"})
			return
		}
		for _, code := range codes {
			for _, permCode := range permCodes {
				if code == permCode {
					c.Next()
					return
				}
			}
		}
		c.AbortWithStatusJSON(403, gin.H{"msg": "权限不足，禁止访问"})
	}
}

// UserPermissionCodes loads permissions once per request, including read endpoints.
func UserPermissionCodes(c *gin.Context) ([]string, error) {
	if value, ok := c.Get("permission_codes"); ok {
		return value.([]string), nil
	}
	roleID, version := c.GetUint("role_id"), c.GetUint64("permission_version")
	if roleID == 0 {
		return nil, nil
	}
	ctx := c.Request.Context()
	key := fmt.Sprintf("perm:v2:role:%d:version:%d", roleID, version)
	payload, cacheErr := CacheGet(ctx, key)
	var codes []string
	if cacheErr == nil && json.Unmarshal([]byte(payload), &codes) == nil && codes != nil {
		c.Set("permission_codes", codes)
		return codes, nil
	}

	cacheStats.Add("permission_db_fallback", 1)
	codes = make([]string, 0)
	if err := database.DB.WithContext(ctx).Table("permissions").
		Joins("JOIN role_permissions ON role_permissions.permission_id = permissions.id").
		Joins("JOIN roles ON roles.id = role_permissions.role_id").
		Where("roles.id = ? AND roles.permission_version = ? AND roles.delete_time IS NULL", roleID, version).
		Pluck("permissions.code", &codes).Error; err != nil {
		return nil, err
	}
	if cacheErr == nil || errors.Is(cacheErr, redis.Nil) {
		CacheJSON(ctx, key, codes, PermissionCacheTTL)
	}
	c.Set("permission_codes", codes)
	return codes, nil
}

// RequireRole 根据数据库中的当前角色进行校验，不信任 JWT 中可能过期的 RoleCode。
// 该中间件用于用户管理等必须硬性限制到特定角色的高风险接口。
func RequireRole(roleCode string) gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.GetUint("user_id") == 0 {
			utils.Unauthorized(c, "未登录")
			c.Abort()
			return
		}
		if c.GetString("role_code") != roleCode {
			utils.Forbidden(c, "当前角色无权访问该功能")
			c.Abort()
			return
		}

		c.Next()
	}
}

// RequireReviewerAccess grants review-task access to the expert role or to an
// eligible account with at least one active task assigned in registration settings.
func RequireReviewerAccess() gin.HandlerFunc {
	return func(c *gin.Context) {
		userIDValue, exists := c.Get("user_id")
		if !exists {
			utils.Unauthorized(c, "请先登录")
			c.Abort()
			return
		}
		userID, ok := userIDValue.(uint)
		if !ok || userID == 0 {
			utils.Forbidden(c, "用户信息无效，禁止访问")
			c.Abort()
			return
		}

		roleCode := c.GetString("role_code")
		if roleCode == "expert" {
			c.Next()
			return
		}
		if !models.IsReviewEligibleRole(roleCode) {
			utils.Forbidden(c, "当前角色不能承担评审任务")
			c.Abort()
			return
		}

		var taskCount int64
		if err := database.DB.WithContext(c.Request.Context()).Model(&models.ReviewTask{}).
			Where("expert_id = ?", userID).Count(&taskCount).Error; err != nil {
			utils.InternalServerError(c, "检查评审任务权限失败", err)
			c.Abort()
			return
		}
		if taskCount == 0 {
			utils.Forbidden(c, "尚未被分配评审任务")
			c.Abort()
			return
		}

		c.Next()
	}
}
