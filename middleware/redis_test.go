package middleware

import (
	"context"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/require"
)

func TestCacheGenerationIgnoresLateWrites(t *testing.T) {
	usePermissionRedis(t)
	ctx := t.Context()
	oldKey := VersionedCacheKey(ctx, NoticeListCache, "page-1")
	require.NotEmpty(t, oldKey)

	InvalidateCaches(ctx, NoticeListCache)
	newKey := VersionedCacheKey(ctx, NoticeListCache, "page-1")
	require.NotEqual(t, oldKey, newKey)
	CacheJSON(ctx, oldKey, "old list", PermissionCacheTTL)
	_, err := CacheGet(ctx, newKey)
	require.ErrorIs(t, err, redis.Nil)
}

func TestCacheGenerationDoesNotReuseAnEvictedVersion(t *testing.T) {
	server := usePermissionRedis(t)
	ctx := t.Context()
	oldKey := VersionedCacheKey(ctx, DashboardCache, "overview")
	CacheJSON(ctx, oldKey, "old data", PermissionCacheTTL)
	server.Del("cache:generation:" + DashboardCache)
	newKey := VersionedCacheKey(ctx, DashboardCache, "overview")
	require.NotEmpty(t, newKey)
	require.NotEqual(t, oldKey, newKey)
}

func TestInitRedisIsOptional(t *testing.T) {
	previous := RedisClient
	t.Cleanup(func() { require.NoError(t, CloseRedis()); RedisClient = previous })
	server := miniredis.RunT(t)
	previousHost, previousPort := viper.GetString("redis.host"), viper.GetInt("redis.port")
	viper.Set("redis.host", server.Host())
	viper.Set("redis.port", server.Port())
	t.Cleanup(func() { viper.Set("redis.host", previousHost); viper.Set("redis.port", previousPort) })
	server.Close()
	InitRedis()
	require.NotNil(t, RedisClient)
	require.Empty(t, VersionedCacheKey(t.Context(), DashboardCache, "overview"))
}

func localRedis(t *testing.T) *redis.Client {
	t.Helper()
	client := redis.NewClient(&redis.Options{Addr: miniredis.RunT(t).Addr()})
	t.Cleanup(func() { _ = client.Close() })
	return client
}

func withRedisClient(t *testing.T, client *redis.Client) {
	t.Helper()
	previous := RedisClient
	RedisClient = client
	t.Cleanup(func() { RedisClient = previous })
}

func TestCacheInvalidationRetriesAfterRedisRecovers(t *testing.T) {
	server := usePermissionRedis(t)
	initialClient := RedisClient
	const namespace = "redis-recovery-test"
	defer pendingInvalidations.Delete(namespace)
	oldKey := VersionedCacheKey(t.Context(), namespace, "summary")
	CacheJSON(t.Context(), oldKey, "old data", PermissionCacheTTL)

	unavailable := redis.NewClient(&redis.Options{Addr: server.Addr()})
	require.NoError(t, unavailable.Close())
	RedisClient = unavailable
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	InvalidateCaches(ctx, namespace)
	require.Empty(t, VersionedCacheKey(t.Context(), namespace, "summary"))

	RedisClient = initialClient
	newKey, value := ReadVersionedCache(t.Context(), namespace, "summary")
	require.NotEmpty(t, newKey)
	require.NotEqual(t, oldKey, newKey)
	require.Empty(t, value)
}
