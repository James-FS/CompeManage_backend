package datasource

import (
	"CompeManage_backend/config"
	"CompeManage_backend/middleware"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

var errDataHallTokenInvalid = errors.New("信息门户令牌无效或已过期")

func dataHallTokenRejected(code int, message string) bool {
	message = strings.ToLower(message)
	return code == http.StatusUnauthorized ||
		(strings.Contains(message, "token") || strings.Contains(message, "令牌")) &&
			(strings.Contains(message, "expired") || strings.Contains(message, "invalid") ||
				strings.Contains(message, "过期") || strings.Contains(message, "失效") || strings.Contains(message, "无效"))
}

type dataHallTokenRequest struct {
	done  chan struct{}
	token string
	err   error
}

var dataHallTokenRequests sync.Map

func getDataHallToken(key, rejected string) (string, error) {
	ctx := context.Background()
	key += ":v2"
	for {
		if token, err := middleware.CacheGet(ctx, key); err == nil && token != "" && token != rejected {
			return token, nil
		}
		request := &dataHallTokenRequest{done: make(chan struct{})}
		pending, shared := dataHallTokenRequests.LoadOrStore(key, request)
		if shared {
			other := pending.(*dataHallTokenRequest)
			<-other.done
			if other.err != nil || other.token != rejected {
				return other.token, other.err
			}
			// A refresh must not reuse the token the upstream just rejected.
			continue
		}

		// Recheck when the previous flight completed between the first read and registration.
		if token, err := middleware.CacheGet(ctx, key); err == nil && token != "" && token != rejected {
			request.token = token
		} else {
			request.token, request.err = requestDataHallToken(ctx, key)
		}
		dataHallTokenRequests.Delete(key)
		close(request.done)
		return request.token, request.err
	}
}

func requestDataHallToken(ctx context.Context, key string) (string, error) {
	authURL := fmt.Sprintf("%s/open_api/authentication/get_access_token?key=%s&secret=%s",
		config.AppConfig.DataHall.BaseURL,
		url.QueryEscape(config.AppConfig.DataHall.Key),
		url.QueryEscape(config.AppConfig.DataHall.Secret),
	)
	started := time.Now()
	resp, err := httpClient.Get(authURL)
	if err != nil {
		var requestError *url.Error
		if errors.As(err, &requestError) {
			err = requestError.Err
		}
		return "", fmt.Errorf("获取 token 请求失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("获取 token 失败: HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseSize))
	if err != nil {
		return "", fmt.Errorf("读取 token 响应失败: %w", err)
	}
	var result tokenResponse
	if err := json.Unmarshal(body, &result); err != nil {
		return "", fmt.Errorf("解析 token 响应失败: %w", err)
	}
	if result.Code != 10000 {
		return "", fmt.Errorf("获取 token 失败: code=%d, msg=%s", result.Code, result.Message)
	}
	token := result.Result.AccessToken
	if token == "" {
		return "", errors.New("信息门户返回空 token")
	}

	lifetime := time.Duration(min(result.Result.ExpiresIn, 24*60*60)) * time.Second
	if lifetime > 0 {
		margin := min(lifetime/10, time.Minute)
		middleware.CacheSet(ctx, key, token, lifetime-margin-time.Since(started))
	}
	return token, nil
}

func fetchWithDataHallToken[T any](key string, fetch func(string) (T, error)) (result T, err error) {
	token, err := getDataHallToken(key, "")
	if err != nil {
		return result, err
	}
	result, err = fetch(token)
	if !errors.Is(err, errDataHallTokenInvalid) {
		return result, err
	}
	token, err = getDataHallToken(key, token)
	if err != nil {
		return result, err
	}
	return fetch(token)
}
