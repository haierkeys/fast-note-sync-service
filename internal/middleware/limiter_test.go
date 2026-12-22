package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/haierkeys/fast-note-sync-service/pkg/limiter"
)

// newFailureLimiterRouter 构建只挂 FailureRateLimiter 的最小测试路由，返回已处理请求数。
func newFailureLimiterRouter(capacity int64) (*gin.Engine, *int) {
	global := limiter.NewMethodLimiter().AddBuckets(limiter.BucketRule{
		Key:          "/api/user/login",
		FillInterval: time.Hour,
		Capacity:     capacity,
		Quantum:      capacity,
	})
	r := gin.New()
	_ = r.SetTrustedProxies(nil)
	r.Use(FailureRateLimiter(global))
	handled := 0
	r.POST("/api/user/login", func(c *gin.Context) {
		handled++
		if c.Query("ok") == "1" {
			c.Set(LoginSucceededKey, true)
		}
		c.Status(http.StatusUnauthorized)
	})
	return r, &handled
}

// 成功登录置位 LoginSucceededKey 后不消耗全局额度，失败登录才扣减。
func TestFailureRateLimiterOnlyCountsFailedRequests(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r, handled := newFailureLimiterRouter(2)

	post := func(ok bool) {
		target := "/api/user/login"
		if ok {
			target += "?ok=1"
		}
		request := httptest.NewRequest(http.MethodPost, target, nil)
		request.RemoteAddr = "198.51.100.10:1000"
		r.ServeHTTP(httptest.NewRecorder(), request)
	}

	for i := 0; i < 5; i++ {
		post(true)
	}
	if *handled != 5 {
		t.Fatalf("successful logins must not consume global quota, got %d handled out of 5", *handled)
	}

	post(false)
	post(false)
	if *handled != 7 {
		t.Fatalf("failed logins must consume quota, expected 7 handled, got %d", *handled)
	}
	// 额度耗尽后，后续失败请求不再进入处理器。
	post(false)
	if *handled != 7 {
		t.Fatalf("requests beyond the global quota must be rejected, got %d handled", *handled)
	}
}

// 未配置限流规则的路由不经过兜底桶，直接放行。
func TestFailureRateLimiterPassesRoutesWithoutRule(t *testing.T) {
	gin.SetMode(gin.TestMode)
	global := limiter.NewMethodLimiter().AddBuckets(limiter.BucketRule{
		Key:          "/api/user/login",
		FillInterval: time.Hour,
		Capacity:     1,
		Quantum:      1,
	})
	r := gin.New()
	_ = r.SetTrustedProxies(nil)
	r.Use(FailureRateLimiter(global))
	handled := 0
	r.POST("/api/user/other", func(c *gin.Context) {
		handled++
		c.Status(http.StatusOK)
	})
	request := httptest.NewRequest(http.MethodPost, "/api/user/other", nil)
	request.RemoteAddr = "198.51.100.10:1000"
	r.ServeHTTP(httptest.NewRecorder(), request)
	if handled != 1 {
		t.Fatalf("route without a rate-limit rule must pass through, got %d handled", handled)
	}
}
