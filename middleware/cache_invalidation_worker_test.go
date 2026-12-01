package middleware

import (
	"CompeManage_backend/database"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func TestCacheOutboxRetriesFailedInvalidation(t *testing.T) {
	server := usePermissionRedis(t)
	client := RedisClient
	mock := setupAuthMiddlewareDBMock(t)
	ctx := t.Context()
	key := VersionedCacheKey(ctx, NoticeListCache, "latest")
	CacheSet(ctx, key, "old notice", 5*time.Minute)

	expectEvent := func() {
		mock.ExpectBegin()
		mock.ExpectQuery("SELECT .* FROM .cache_invalidation_events.*FOR UPDATE SKIP LOCKED").
			WillReturnRows(sqlmock.NewRows([]string{"id", "namespace"}).AddRow(1, NoticeListCache))
	}
	expectEvent()
	mock.ExpectRollback()
	offline := redis.NewClient(&redis.Options{Addr: server.Addr()})
	require.NoError(t, offline.Close())
	RedisClient = offline
	require.Error(t, publishPendingCacheInvalidations(ctx, database.DB))

	RedisClient = client
	expectEvent()
	mock.ExpectExec("DELETE FROM .cache_invalidation_events.").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	require.NoError(t, publishPendingCacheInvalidations(ctx, database.DB))
	newKey, data := ReadVersionedCache(ctx, NoticeListCache, "latest")
	require.NotEmpty(t, newKey)
	require.NotEqual(t, key, newKey)
	require.Empty(t, data)
	require.NoError(t, mock.ExpectationsWereMet())
}
