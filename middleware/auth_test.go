package middleware

import (
	"CompeManage_backend/database"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
)

func setupAuthMiddlewareDBMock(t *testing.T) sqlmock.Sqlmock {
	t.Helper()
	sqlDB, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherRegexp))
	assert.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })

	gormDB, err := gorm.Open(mysql.New(mysql.Config{
		Conn:                      sqlDB,
		SkipInitializeWithVersion: true,
	}), &gorm.Config{})
	assert.NoError(t, err)
	database.DB = gormDB
	return mock
}

func TestRequirePermission_DeniedPermissionCacheReturnsForbidden(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mr := miniredis.RunT(t)
	defer mr.Close()

	previousRedisClient := RedisClient
	RedisClient = redis.NewClient(&redis.Options{Addr: mr.Addr()})
	defer func() {
		_ = RedisClient.Close()
		RedisClient = previousRedisClient
	}()

	ctx := context.Background()
	cacheKey := "perm:v2:role:1:version:1"
	assert.NoError(t, RedisClient.Set(ctx, cacheKey, "[]", 5*time.Minute).Err())

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/summary/1", nil)
	c.Set("user_id", uint(1))
	c.Set("role_id", uint(1))
	c.Set("permission_version", uint64(1))

	RequirePermission("summary:edit")(c)

	assert.Equal(t, http.StatusForbidden, w.Code)
	assert.Contains(t, w.Body.String(), "权限不足")
}

func TestRequireRole_AllowsMatchingSingleRole(t *testing.T) {
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/perm/member/list", nil)
	c.Set("user_id", uint(7))
	c.Set("role_code", "school_admin")

	RequireRole("school_admin")(c)

	assert.False(t, c.IsAborted())
	assert.Equal(t, "school_admin", c.GetString("role_code"))
}

func TestRequireRole_DeniesNonMatchingOrDuplicateRole(t *testing.T) {
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/perm/member/list", nil)
	c.Set("user_id", uint(8))

	RequireRole("school_admin")(c)

	assert.True(t, c.IsAborted())
	assert.Equal(t, http.StatusForbidden, w.Code)
}

func TestRequireRole_NoAuthenticatedUser(t *testing.T) {
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/perm/member/list", nil)

	RequireRole("school_admin")(c)

	assert.True(t, c.IsAborted())
	assert.Equal(t, http.StatusUnauthorized, w.Code)
}
