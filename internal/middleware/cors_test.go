package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/haierkeys/fast-note-sync-service/internal/config"
	"github.com/stretchr/testify/require"
)

func TestCORSRESTOAuthDiscovery(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cfg := config.OAuthConfig{
		Enabled: true,
		REST: config.RESTOAuthConfig{
			Enabled: true, Resource: "https://notes.example/notes/api/",
		},
	}
	for _, tt := range []struct {
		name, method, origin string
		status               int
		allowed              bool
	}{
		{"allowed browser discovery", http.MethodGet, "https://client.example", http.StatusUnauthorized, true},
		{"allowed preflight", http.MethodOptions, "https://client.example", http.StatusNoContent, true},
		{"unlisted browser", http.MethodGet, "https://unlisted.example", http.StatusUnauthorized, false},
		{"unlisted preflight", http.MethodOptions, "https://unlisted.example", http.StatusNoContent, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := gin.New()
			r.Use(Cors([]string{"https://client.example"}, ""))
			r.Use(RESTOAuthWithConfig(cfg, "test-secret", &fakeMiddlewareTokenService{}, nil))
			r.GET("/api/note", func(c *gin.Context) { t.Error("unauthenticated handler reached") })
			req := httptest.NewRequest(tt.method, "/api/note", nil)
			req.Header.Set("Origin", tt.origin)
			if tt.method == http.MethodOptions {
				req.Header.Set("Access-Control-Request-Method", "GET")
				req.Header.Set("Access-Control-Request-Headers", "authorization")
			}
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			require.Equal(t, tt.status, w.Code)
			if tt.allowed {
				require.Equal(t, tt.origin, w.Header().Get("Access-Control-Allow-Origin"))
				require.Equal(t, "WWW-Authenticate", w.Header().Get("Access-Control-Expose-Headers"))
			} else {
				require.Empty(t, w.Header().Get("Access-Control-Allow-Origin"))
			}
			if tt.method == http.MethodGet {
				require.Equal(t, `Bearer resource_metadata="https://notes.example/.well-known/oauth-protected-resource/notes/api"`, w.Header().Get("WWW-Authenticate"))
			} else {
				require.Contains(t, w.Header().Get("Access-Control-Allow-Headers"), "Authorization")
				require.Empty(t, w.Header().Get("WWW-Authenticate"))
			}
		})
	}
}
