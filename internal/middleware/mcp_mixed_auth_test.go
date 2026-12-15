package middleware

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/haierkeys/fast-note-sync-service/internal/config"
	"github.com/haierkeys/fast-note-sync-service/internal/domain"
	internaloauth "github.com/haierkeys/fast-note-sync-service/internal/oauth"
	pkgapp "github.com/haierkeys/fast-note-sync-service/pkg/app"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var (
	errFakeInvalidToken      = errors.New("invalid token")
	errFakeInsufficientScope = internaloauth.ErrInsufficientScope
)

type fakeMCPOAuthVerifier struct {
	claims     *MCPOAuthClaims
	err        error
	calls      int
	clientType string
}

func (v *fakeMCPOAuthVerifier) VerifyBearerToken(ctx context.Context, token string, clientType string) (*MCPOAuthClaims, error) {
	v.calls++
	v.clientType = clientType
	return v.claims, v.err
}

func runMCPMixedAuthMiddleware(t *testing.T, cfg config.OAuthConfig, tokenService *fakeMiddlewareTokenService, verifier MCPOAuthVerifier, req *http.Request) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)

	router := gin.New()
	router.Use(MCPMixedAuthWithConfig("test-secret", tokenService, MCPMixedAuthConfig{
		OAuthEnabled:         cfg.Enabled,
		Resource:             cfg.Resource,
		AllowStaticFNSToken:  cfg.AllowStaticFNSToken,
		Verifier:             verifier,
		DefaultClient:        cfg.DefaultClient,
		DefaultClientName:    cfg.DefaultClientName,
		DefaultClientVersion: cfg.DefaultClientVersion,
	}))
	router.Any("/api/mcp", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{
			"uid":    pkgapp.GetUID(c),
			"scope":  c.GetString("scope"),
			"client": c.GetHeader("X-Client"),
		})
	})

	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, req)
	return recorder
}

func validMCPStaticTokenService() *fakeMiddlewareTokenService {
	return &fakeMiddlewareTokenService{activeToken: &domain.AuthToken{
		ID:          2,
		UID:         1,
		TokenString: "nonce-ok",
		Status:      1,
		Scope:       "p:mcp c:ObsidianPlugin f:*",
		IssueType:   2,
		ExpiredAt:   time.Now().Add(time.Hour),
	}}
}

func TestMCPMixedAuthWithConfig_DisabledUsesUserAuthTokenCompatibility(t *testing.T) {
	token := newMiddlewareJWT(t, "test-secret", "nonce-ok")
	req := httptest.NewRequest(http.MethodGet, "/api/mcp?token="+token, nil)
	req.Header.Set("X-Client", "ObsidianPlugin")
	req.Header.Set("User-Agent", "Obsidian")

	recorder := runMCPMixedAuthMiddleware(t, config.OAuthConfig{}, validMCPStaticTokenService(), nil, req)

	require.Equal(t, http.StatusOK, recorder.Code)
	assert.Contains(t, recorder.Body.String(), `"uid":1`)
	assert.Contains(t, recorder.Body.String(), `"scope":"p:mcp c:ObsidianPlugin f:*"`)
}

// TestMCPMixedAuthWithConfig_DisabledMissingTokenReturnsUnauthorizedChallenge verifies that
// unauthenticated /api/mcp requests return 401 + WWW-Authenticate when OAuth is disabled.
// TestMCPMixedAuthWithConfig_DisabledMissingTokenReturnsUnauthorizedChallenge 验证在关闭 OAuth 时，
// 未携带 Token 请求 /api/mcp 返回 401 及 WWW-Authenticate 质询头。
func TestMCPMixedAuthWithConfig_DisabledMissingTokenReturnsUnauthorizedChallenge(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/api/mcp", nil)

	recorder := runMCPMixedAuthMiddleware(t, config.OAuthConfig{}, validMCPStaticTokenService(), nil, req)

	require.Equal(t, http.StatusUnauthorized, recorder.Code)
	assert.Contains(t, recorder.Header().Get("WWW-Authenticate"), `Bearer`)
	assert.Contains(t, recorder.Header().Get("WWW-Authenticate"), `error="invalid_token"`)
	assert.Contains(t, recorder.Body.String(), `"error":"invalid_token"`)
	assert.Contains(t, recorder.Body.String(), `"mcp/www_authenticate"`)
	assert.NotContains(t, recorder.Body.String(), `"uid"`)
}

// TestMCPMixedAuthWithConfig_DisabledInvalidTokenReturnsUnauthorizedChallenge verifies that
// invalid Bearer tokens on /api/mcp return 401 + WWW-Authenticate when OAuth is disabled.
// TestMCPMixedAuthWithConfig_DisabledInvalidTokenReturnsUnauthorizedChallenge 验证在关闭 OAuth 时，
// 携带无效 Bearer Token 请求 /api/mcp 返回 401 及 WWW-Authenticate 质询头。
func TestMCPMixedAuthWithConfig_DisabledInvalidTokenReturnsUnauthorizedChallenge(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/api/mcp", nil)
	req.Header.Set("Authorization", "Bearer invalid-token")

	recorder := runMCPMixedAuthMiddleware(t, config.OAuthConfig{}, validMCPStaticTokenService(), nil, req)

	require.Equal(t, http.StatusUnauthorized, recorder.Code)
	assert.Contains(t, recorder.Header().Get("WWW-Authenticate"), `Bearer`)
	assert.Contains(t, recorder.Header().Get("WWW-Authenticate"), `error="invalid_token"`)
	assert.Contains(t, recorder.Body.String(), `"error":"invalid_token"`)
	assert.NotContains(t, recorder.Body.String(), `"uid"`)
}

// TestMCPMixedAuthWithConfig_DisabledValidTokenInjectsTokenAttributes verifies that
// valid static tokens inject the same context attributes as UserAuthTokenWithConfig when OAuth is disabled.
// TestMCPMixedAuthWithConfig_DisabledValidTokenInjectsTokenAttributes 验证在关闭 OAuth 时，
// 有效静态 Token 注入与 UserAuthTokenWithConfig 一致的上下文属性。
func TestMCPMixedAuthWithConfig_DisabledValidTokenInjectsTokenAttributes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	tokenSvc := &fakeMiddlewareTokenService{activeToken: &domain.AuthToken{
		ID:          2,
		UID:         1,
		TokenString: "nonce-ok",
		Status:      1,
		Scope:       "p:mcp c:ObsidianPlugin f:*",
		Vaults:      "vault-a",
		IssueType:   2,
		ClientType:  "ObsidianPlugin",
		ExpiredAt:   time.Now().Add(time.Hour),
	}}

	router := gin.New()
	router.Use(MCPMixedAuthWithConfig("test-secret", tokenSvc, MCPMixedAuthConfig{OAuthEnabled: false}))
	router.POST("/api/mcp", func(c *gin.Context) {
		assert.Equal(t, int64(1), pkgapp.GetUID(c))
		assert.Equal(t, "p:mcp c:ObsidianPlugin f:*", c.GetString("scope"))
		assert.Equal(t, "vault-a", c.GetString("vaults"))
		assert.Equal(t, 2, c.GetInt("token_issue_type"))
		assert.Equal(t, "ObsidianPlugin", c.GetString("token_client_type"))
		c.Status(http.StatusOK)
	})

	token := newMiddlewareJWT(t, "test-secret", "nonce-ok")
	req := httptest.NewRequest(http.MethodPost, "/api/mcp", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-Client", "ObsidianPlugin")

	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, req)

	require.Equal(t, http.StatusOK, recorder.Code)
}

func TestMCPMixedAuthWithConfig_EnabledAllowsOldStaticToken(t *testing.T) {
	token := newMiddlewareJWT(t, "test-secret", "nonce-ok")
	verifier := &fakeMCPOAuthVerifier{err: errFakeInvalidToken}
	req := httptest.NewRequest(http.MethodPost, "/api/mcp", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-Client", "ObsidianPlugin")
	req.Header.Set("User-Agent", "Obsidian")

	recorder := runMCPMixedAuthMiddleware(t, config.OAuthConfig{
		Enabled:             true,
		Resource:            "https://example.test/api/mcp",
		AllowStaticFNSToken: true,
	}, validMCPStaticTokenService(), verifier, req)

	require.Equal(t, http.StatusOK, recorder.Code)
	assert.Equal(t, 0, verifier.calls)
	assert.Contains(t, recorder.Body.String(), `"uid":1`)
}

func TestMCPMixedAuthWithConfig_MissingOAuthTokenReturnsBearerChallenge(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/api/mcp", nil)

	recorder := runMCPMixedAuthMiddleware(t, config.OAuthConfig{
		Enabled:  true,
		Resource: "https://example.test/api/mcp",
	}, validMCPStaticTokenService(), nil, req)

	require.Equal(t, http.StatusUnauthorized, recorder.Code)
	assert.Contains(t, recorder.Header().Get("WWW-Authenticate"), `Bearer`)
	assert.Contains(t, recorder.Header().Get("WWW-Authenticate"), `resource="https://example.test/api/mcp"`)
	assert.Contains(t, recorder.Header().Get("WWW-Authenticate"), `resource_metadata="https://example.test/.well-known/oauth-protected-resource/api/mcp"`)
}

func TestMCPMixedAuthWithConfig_InsufficientOAuthScopeReturnsForbidden(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/api/mcp", nil)
	req.Header.Set("Authorization", "Bearer oauth-token")

	recorder := runMCPMixedAuthMiddleware(t, config.OAuthConfig{
		Enabled:       true,
		Resource:      "https://example.test/api/mcp",
		DefaultClient: "ChatGPT",
	}, validMCPStaticTokenService(), &fakeMCPOAuthVerifier{err: errFakeInsufficientScope}, req)

	require.Equal(t, http.StatusForbidden, recorder.Code)
	assert.Contains(t, recorder.Header().Get("WWW-Authenticate"), `error="insufficient_scope"`)
}

func TestMCPMixedAuthWithConfig_OAuthSuccessSetsUserScopeAndClientDefaults(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/api/mcp", nil)
	req.Header.Set("Authorization", "Bearer oauth-token")

	recorder := runMCPMixedAuthMiddleware(t, config.OAuthConfig{
		Enabled:           true,
		Resource:          "https://example.test/api/mcp",
		DefaultClient:     "ChatGPT",
		DefaultClientName: "ChatGPT",
	}, validMCPStaticTokenService(), &fakeMCPOAuthVerifier{claims: &MCPOAuthClaims{
		UID:   7,
		Scope: "p:mcp c:ChatGPT f:*",
	}}, req)

	require.Equal(t, http.StatusOK, recorder.Code)
	assert.Contains(t, recorder.Body.String(), `"uid":7`)
	assert.Contains(t, recorder.Body.String(), `"scope":"p:mcp c:ChatGPT f:*"`)
	assert.Contains(t, recorder.Body.String(), `"client":"ChatGPT"`)
}

func TestRequiredOAuthScopes_DefaultFNSScopeDisablesRequiredScopes(t *testing.T) {
	got := requiredOAuthScopes(config.OAuthConfig{
		RequiredScopes:  []string{"notes:read"},
		DefaultFNSScope: "p:mcp c:* f:*",
	})

	assert.Empty(t, got)
}

func TestRequiredOAuthScopes_UsesConfiguredScopesWithoutDefaultFNSScope(t *testing.T) {
	got := requiredOAuthScopes(config.OAuthConfig{
		RequiredScopes: []string{"notes:read"},
	})

	assert.Equal(t, []string{"notes:read"}, got)
}
