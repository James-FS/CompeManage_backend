package middleware

import (
	"CompeManage_backend/config"
	"CompeManage_backend/logger"
	"CompeManage_backend/models"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"expvar"
	"net"
	"strconv"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

var RedisClient *redis.Client

const cacheTimeout = 150 * time.Millisecond

const (
	CompetitionListCache = models.CompetitionListCache
	DashboardCache       = models.DashboardCache
	NoticeListCache      = models.NoticeListCache
)

var cacheStats = expvar.NewMap("redis_cache")
var pendingInvalidations sync.Map

func InitRedis() {
	host := config.GetString("redis.host")
	if host == "" {
		host = "localhost"
	}
	port := config.GetInt("redis.port")
	if port == 0 {
		port = 6379
	}
	poolSize := config.GetInt("redis.pool_size")
	if poolSize == 0 {
		poolSize = 50
	}

	RedisClient = redis.NewClient(&redis.Options{
		Addr:                  net.JoinHostPort(host, strconv.Itoa(port)),
		Password:              config.GetString("redis.password"),
		DB:                    config.GetInt("redis.db"),
		MaxRetries:            config.GetInt("redis.max_retries"),
		PoolSize:              poolSize,
		DialTimeout:           cacheTimeout,
		ReadTimeout:           cacheTimeout,
		WriteTimeout:          cacheTimeout,
		ContextTimeoutEnabled: true,
	})

	ctx, cancel := context.WithTimeout(context.Background(), cacheTimeout)
	defer cancel()
	if err := RedisClient.Ping(ctx).Err(); err != nil {
		logger.Error("Redis暂不可用，使用数据库处理缓存查询", "error", err)
		return
	}
	logger.Info("Redis启动成功", "host", host, "port", port)
}

func GetRedisClient() *redis.Client { return RedisClient }

func CloseRedis() error {
	if RedisClient == nil {
		return nil
	}
	err := RedisClient.Close()
	RedisClient = nil
	return err
}

var errCacheUnavailable = errors.New("cache unavailable")

func CacheGet(ctx context.Context, key string) (string, error) {
	if RedisClient == nil || key == "" {
		return "", errCacheUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, cacheTimeout)
	defer cancel()
	value, err := RedisClient.WithTimeout(cacheTimeout).Get(ctx, key).Result()
	switch {
	case errors.Is(err, redis.Nil):
		cacheStats.Add("miss", 1)
	case err != nil:
		cacheStats.Add("read_error", 1)
	default:
		cacheStats.Add("hit", 1)
	}
	return value, err
}

func CacheSet(ctx context.Context, key string, value any, ttl time.Duration) {
	if RedisClient == nil || key == "" || ttl <= 0 {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, cacheTimeout)
	defer cancel()
	if err := RedisClient.WithTimeout(cacheTimeout).Set(ctx, key, value, ttl).Err(); err != nil {
		cacheStats.Add("write_error", 1)
	}
}

// CacheJSON refills data on a miss. Redis failures use the database response directly.
func CacheJSON(ctx context.Context, key string, value any, ttl time.Duration) {
	if key == "" {
		return
	}
	payload, err := json.Marshal(value)
	if err != nil {
		cacheStats.Add("encode_error", 1)
		return
	}
	CacheSet(ctx, key, payload, ttl)
}

func ReadVersionedCache(ctx context.Context, namespace, suffix string) (key, value string) {
	key = VersionedCacheKey(ctx, namespace, suffix)
	value, err := CacheGet(ctx, key)
	if err != nil && !errors.Is(err, redis.Nil) {
		cacheStats.Add("fallback", 1)
		return "", ""
	}
	return key, value
}

// VersionedCacheKey snapshots the generation before the database read. A late refill
// can only write to the generation it started with, even after Redis loses a version key.
func VersionedCacheKey(ctx context.Context, namespace, suffix string) string {
	if RedisClient == nil {
		return ""
	}
	key := "cache:generation:" + namespace
	cacheCtx, cancel := context.WithTimeout(ctx, cacheTimeout)
	defer cancel()
	client := RedisClient.WithTimeout(cacheTimeout)
	if pending, exists := pendingInvalidations.Load(namespace); exists {
		if err := client.Set(cacheCtx, key, rand.Text(), 0).Err(); err != nil {
			cacheStats.Add("invalidation_retry_error", 1)
			return ""
		}
		pendingInvalidations.CompareAndDelete(namespace, pending)
	}
	version, err := client.Get(cacheCtx, key).Result()
	if errors.Is(err, redis.Nil) {
		version = rand.Text()
		created, setErr := client.SetNX(cacheCtx, key, version, 0).Result()
		err = setErr
		if err == nil && !created {
			version, err = client.Get(cacheCtx, key).Result()
		}
	}
	if err != nil || version == "" {
		cacheStats.Add("generation_read_error", 1)
		return ""
	}
	return "cache:" + namespace + ":" + version + ":" + suffix
}

// InvalidateCaches runs after a successful database write, even if the caller disconnected.
func InvalidateCaches(ctx context.Context, namespaces ...string) {
	if RedisClient == nil || len(namespaces) == 0 {
		return
	}
	if err := rotateCacheVersions(context.WithoutCancel(ctx), namespaces); err != nil {
		cacheStats.Add("invalidation_error", 1)
		for _, namespace := range namespaces {
			pendingInvalidations.Store(namespace, rand.Text())
		}
		logger.Error("Redis缓存失效失败", "namespaces", namespaces, "error", err)
	}
}

func rotateCacheVersions(ctx context.Context, namespaces []string) error {
	if RedisClient == nil {
		return errCacheUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, cacheTimeout)
	defer cancel()
	values := make([]any, 0, 2*len(namespaces))
	for _, namespace := range namespaces {
		values = append(values, "cache:generation:"+namespace, rand.Text())
	}
	return RedisClient.WithTimeout(cacheTimeout).MSet(ctx, values...).Err()
}

func RedisCacheStats() map[string]int64 {
	stats := make(map[string]int64)
	cacheStats.Do(func(entry expvar.KeyValue) {
		stats[entry.Key] = entry.Value.(*expvar.Int).Value()
	})
	return stats
}
