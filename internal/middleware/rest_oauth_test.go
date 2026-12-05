package middleware

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
	"github.com/haierkeys/fast-note-sync-service/internal/config"
	pkgapp "github.com/haierkeys/fast-note-sync-service/pkg/app"
	"github.com/stretchr/testify/require"
)

func TestRESTOAuth(t *testing.T) {
	gin.SetMode(gin.TestMode)
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	jwks := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"keys": []any{map[string]string{
			"kty": "RSA", "kid": "rest-key", "alg": "RS256", "use": "sig",
			"n": base64.RawURLEncoding.EncodeToString(key.N.Bytes()),
			"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes()),
		}}})
	}))
	defer jwks.Close()
	cfg := config.OAuthConfig{
		Enabled: true, Resource: "https://notes.example/api/mcp", Issuer: "https://issuer.example", JWKSURL: jwks.URL,
		REST:           config.RESTOAuthConfig{Enabled: true, Resource: "https://notes.example/api"},
		SubjectMapping: config.OAuthSubjectMappingConfig{Mode: config.OAuthSubjectMappingFixedUID, FixedUID: 42},
		// These MCP settings must not confer REST permissions or alter REST audience checks.
		Audience: []string{"mcp-audience"}, DefaultFNSScope: "p:* c:* f:*", RequiredScopes: []string{"files:read"},
	}
	tests := []struct {
		name, method, path, scopes, aud, iss string
		expiry                               time.Duration
		status                               int
	}{
		{"note read", "GET", "/api/note", "notes:read", cfg.REST.Resource, cfg.Issuer, time.Hour, 200},
		{"note write", "POST", "/api/note", "notes:read notes:write", cfg.REST.Resource, cfg.Issuer, time.Hour, 200},
		{"note write cannot return existing data without read", "POST", "/api/note/append", "notes:write", cfg.REST.Resource, cfg.Issuer, time.Hour, 403},
		{"history restore cannot return data without read", "PUT", "/api/note/history/restore", "notes:write", cfg.REST.Resource, cfg.Issuer, time.Hour, 403},
		{"write does not grant read", "GET", "/api/note", "notes:write", cfg.REST.Resource, cfg.Issuer, time.Hour, 403},
		{"read cannot write", "POST", "/api/note", "notes:read", cfg.REST.Resource, cfg.Issuer, time.Hour, 403},
		{"vault discovery", "GET", "/api/vault", "vaults:read", cfg.REST.Resource, cfg.Issuer, time.Hour, 200},
		{"vault is not note read", "GET", "/api/note", "vaults:read", cfg.REST.Resource, cfg.Issuer, time.Hour, 403},
		{"note read is not vault discovery", "GET", "/api/vault", "notes:read", cfg.REST.Resource, cfg.Issuer, time.Hour, 403},
		{"file read", "GET", "/api/file", "files:read", cfg.REST.Resource, cfg.Issuer, time.Hour, 200},
		{"file upload", "POST", "/api/file", "files:read files:write", cfg.REST.Resource, cfg.Issuer, time.Hour, 200},
		{"file mutation cannot return metadata without read", "POST", "/api/file/rename", "files:write", cfg.REST.Resource, cfg.Issuer, time.Hour, 403},
		{"folder recursive delete", "DELETE", "/api/folder", "notes:write files:write", cfg.REST.Resource, cfg.Issuer, time.Hour, 200},
		{"folder delete needs file permission", "DELETE", "/api/folder", "notes:write", cfg.REST.Resource, cfg.Issuer, time.Hour, 403},
		{"folder listing needs both", "GET", "/api/folders", "notes:read", cfg.REST.Resource, cfg.Issuer, time.Hour, 403},
		{"MCP audience", "GET", "/api/note", "notes:read", cfg.Resource, cfg.Issuer, time.Hour, 401},
		{"MCP audience override", "GET", "/api/note", "notes:read", "mcp-audience", cfg.Issuer, time.Hour, 401},
		{"wrong issuer", "GET", "/api/note", "notes:read", cfg.REST.Resource, "https://wrong.example", time.Hour, 401},
		{"expired", "GET", "/api/note", "notes:read", cfg.REST.Resource, cfg.Issuer, -time.Hour, 401},
		{"empty scopes", "GET", "/api/note", "", cfg.REST.Resource, cfg.Issuer, time.Hour, 403},
		{"unknown scopes", "GET", "/api/note", "*", cfg.REST.Resource, cfg.Issuer, time.Hour, 403},
		{"admin denied", "GET", "/api/admin/check", "notes:read notes:write files:read files:write vaults:read", cfg.REST.Resource, cfg.Issuer, time.Hour, 403},
		{"token management denied", "POST", "/api/token", "notes:write", cfg.REST.Resource, cfg.Issuer, time.Hour, 403},
		{"vault mutation denied", "POST", "/api/vault", "notes:write", cfg.REST.Resource, cfg.Issuer, time.Hour, 403},
		{"new routes fail closed", "GET", "/api/note/future", "notes:read", cfg.REST.Resource, cfg.Issuer, time.Hour, 403},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tok := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims{"iss": tt.iss, "aud": tt.aud, "sub": "user", "scope": tt.scopes, "exp": time.Now().Add(tt.expiry).Unix()})
			tok.Header["kid"] = "rest-key"
			raw, err := tok.SignedString(key)
			require.NoError(t, err)
			w := serveRESTOAuth(cfg, tt.method, tt.path, "Bearer "+raw, "", &fakeMiddlewareTokenService{})
			require.Equal(t, tt.status, w.Code, w.Body.String())
			if tt.status == 200 {
				require.Contains(t, w.Body.String(), `"uid":42`)
				require.Contains(t, w.Body.String(), `"issueType":0`)
			} else {
				require.Contains(t, w.Header().Get("WWW-Authenticate"), `resource_metadata="https://notes.example/.well-known/oauth-protected-resource/api"`)
				if tt.status == 403 {
					require.Contains(t, w.Header().Get("WWW-Authenticate"), `error="insufficient_scope"`)
				}
			}
		})
	}
	t.Run("missing token", func(t *testing.T) {
		w := serveRESTOAuth(cfg, "GET", "/api/note", "", "", &fakeMiddlewareTokenService{})
		require.Equal(t, 401, w.Code)
		require.NotContains(t, w.Header().Get("WWW-Authenticate"), "invalid_token")
	})
	t.Run("OAuth query token refused", func(t *testing.T) {
		w := serveRESTOAuth(cfg, "GET", "/api/note", "", "?token=oauth-secret", &fakeMiddlewareTokenService{})
		require.Equal(t, 401, w.Code)
		require.NotContains(t, w.Body.String(), "oauth-secret")
	})
	t.Run("invalid signature", func(t *testing.T) {
		w := serveRESTOAuth(cfg, "GET", "/api/note", "Bearer bad-token", "", &fakeMiddlewareTokenService{})
		require.Equal(t, 401, w.Code)
		require.NotContains(t, w.Body.String(), "bad-token")
	})
	t.Run("wrong signature", func(t *testing.T) {
		otherKey, err := rsa.GenerateKey(rand.Reader, 2048)
		require.NoError(t, err)
		tok := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims{"iss": cfg.Issuer, "aud": cfg.REST.Resource, "scope": "notes:read", "exp": time.Now().Add(time.Hour).Unix()})
		tok.Header["kid"] = "rest-key"
		raw, err := tok.SignedString(otherKey)
		require.NoError(t, err)
		w := serveRESTOAuth(cfg, "GET", "/api/note", "Bearer "+raw, "", &fakeMiddlewareTokenService{})
		require.Equal(t, 401, w.Code)
	})
	t.Run("subject mapping fails", func(t *testing.T) {
		broken := cfg
		broken.SubjectMapping.FixedUID = 0
		tok := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims{"iss": cfg.Issuer, "aud": cfg.REST.Resource, "scope": "notes:read", "exp": time.Now().Add(time.Hour).Unix()})
		tok.Header["kid"] = "rest-key"
		raw, err := tok.SignedString(key)
		require.NoError(t, err)
		w := serveRESTOAuth(broken, "GET", "/api/note", "Bearer "+raw, "", &fakeMiddlewareTokenService{})
		require.Equal(t, 401, w.Code)
	})
}

func serveRESTOAuth(cfg config.OAuthConfig, method, path, authorization, query string, tokens *fakeMiddlewareTokenService) *httptest.ResponseRecorder {
	router := gin.New()
	router.Use(RESTOAuthWithConfig(cfg, "test-secret", tokens, nil))
	router.Handle(method, path, func(c *gin.Context) {
		c.JSON(200, gin.H{"uid": pkgapp.GetUID(c), "issueType": c.GetInt("token_issue_type"), "vaults": c.GetString("vaults")})
	})
	req := httptest.NewRequest(method, path+query, nil)
	req.Header.Set("Authorization", authorization)
	req.Header.Set("X-Client", "webgui") // Spoofing a WebGUI header confers no extra authority.
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	return w
}

func TestRESTOAuthStaticCompatibility(t *testing.T) {
	gin.SetMode(gin.TestMode)
	tokens := validMCPStaticTokenService()
	tokens.activeToken.Scope = "p:rest c:webgui f:note_r"
	tokens.activeToken.Vaults = "private-vault"
	raw := newMiddlewareJWT(t, "test-secret", "nonce-ok")
	for _, enabled := range []bool{false, true} {
		cfg := config.OAuthConfig{Enabled: true, REST: config.RESTOAuthConfig{Enabled: enabled, Resource: "https://notes.example/api"}}
		w := serveRESTOAuth(cfg, "GET", "/api/note", "Bearer "+raw, "", tokens)
		require.Equal(t, 200, w.Code, w.Body.String())
		require.Contains(t, w.Body.String(), `"issueType":2`)
		require.Contains(t, w.Body.String(), `"vaults":"private-vault"`)
	}
	// A stateful token with only note read permission cannot write, even with OAuth enabled.
	cfg := config.OAuthConfig{Enabled: true, REST: config.RESTOAuthConfig{Enabled: true, Resource: "https://notes.example/api"}}
	w := serveRESTOAuth(cfg, "POST", "/api/note", "Bearer "+raw, "", tokens)
	require.NotEqual(t, 200, w.Code)
}
