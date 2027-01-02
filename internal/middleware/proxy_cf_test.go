package middleware

import (
	"github.com/gin-gonic/gin"
	"net/http/httptest"
	"testing"
)

func TestProxyDynamicCloudflareTrust(t *testing.T) {
	enabled := false
	router := gin.New()
	router.Use(ProxyWithConfig(nil, func() bool { return enabled }))
	router.GET("/", func(c *gin.Context) { c.String(200, c.Request.RemoteAddr) })
	for _, tc := range []struct {
		trust                bool
		remote, header, want string
	}{
		{false, "127.0.0.1:10", "8.8.8.8", "127.0.0.1:10"},
		{true, "127.0.0.1:10", "2001:db8::1", "[2001:db8::1]:0"},
		{true, "127.0.0.1:10", "invalid", "127.0.0.1:10"},
		{true, "192.0.2.1:10", "8.8.8.8", "192.0.2.1:10"},
	} {
		enabled = tc.trust
		req := httptest.NewRequest("GET", "/", nil)
		req.RemoteAddr = tc.remote
		req.Header.Set("CF-Connecting-IP", tc.header)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if got := rec.Body.String(); got != tc.want {
			t.Errorf("%+v: got %s", tc, got)
		}
	}
}
