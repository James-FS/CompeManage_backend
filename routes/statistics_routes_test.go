package routes

import (
	"CompeManage_backend/database"
	"CompeManage_backend/middleware"
	"CompeManage_backend/utils"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
)

func TestStatisticsRoutesUseCurrentSchoolAdminRole(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })
	db, err := gorm.Open(mysql.New(mysql.Config{Conn: sqlDB, SkipInitializeWithVersion: true}), &gorm.Config{})
	require.NoError(t, err)
	previousDB := database.DB
	database.DB = db
	t.Cleanup(func() { database.DB = previousDB })

	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	previousRedis := middleware.RedisClient
	middleware.RedisClient = client
	t.Cleanup(func() {
		middleware.RedisClient = previousRedis
		_ = client.Close()
	})
	const overview = "/api/statistics/dashboard"
	const competitions = "/api/statistics/dashboard/competitions"
	cacheKey := middleware.VersionedCacheKey(t.Context(), middleware.DashboardCache, "v6:1:school_admin:0:m6")
	require.NotEmpty(t, cacheKey)
	require.NoError(t, client.Set(t.Context(), cacheKey, `{"total_competitions":7}`, time.Minute).Err())

	token, err := utils.GenerateToken(1, "test-admin", "school_admin")
	require.NoError(t, err)
	router := gin.New()
	SetupRoutes(router)

	for _, path := range []string{overview, competitions} {
		t.Run(path, func(t *testing.T) {
			send := func(token string) *httptest.ResponseRecorder {
				req := httptest.NewRequest(http.MethodGet, path, nil)
				if token != "" {
					req.Header.Set("Authorization", "Bearer "+token)
				}
				w := httptest.NewRecorder()
				router.ServeHTTP(w, req)
				return w
			}
			require.Equal(t, http.StatusUnauthorized, send("").Code)

			mock.ExpectQuery("SELECT roles.id AS role_id").WithArgs(uint(1), 2).
				WillReturnRows(sqlmock.NewRows([]string{"role_id", "permission_version", "role_code", "managed_college_id"}).
					AddRow(1, 1, "school_admin", nil))
			if path == competitions {
				mock.ExpectQuery(`SELECT count\(\*\) FROM .comp_directories`).
					WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
			}
			allowed := send(token)
			require.Equal(t, http.StatusOK, allowed.Code, allowed.Body.String())
			if path == overview {
				require.JSONEq(t, `{"total_competitions":7}`, allowed.Body.String())
			}

			for _, currentRole := range []string{"college_admin", "competition_manager", "student"} {
				mock.ExpectQuery("SELECT roles.id AS role_id").WithArgs(uint(1), 2).
					WillReturnRows(sqlmock.NewRows([]string{"role_id", "permission_version", "role_code", "managed_college_id"}).
						AddRow(2, 1, currentRole, 12))
				denied := send(token)
				require.Equal(t, http.StatusForbidden, denied.Code, denied.Body.String())
				require.NotContains(t, denied.Body.String(), "total_competitions")
			}
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}
