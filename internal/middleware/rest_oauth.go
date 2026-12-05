package middleware

import (
	"errors"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/haierkeys/fast-note-sync-service/internal/config"
	"github.com/haierkeys/fast-note-sync-service/internal/domain"
	internaloauth "github.com/haierkeys/fast-note-sync-service/internal/oauth"
	"github.com/haierkeys/fast-note-sync-service/internal/service"
	pkgapp "github.com/haierkeys/fast-note-sync-service/pkg/app"
)

// RESTOAuthWithConfig preserves stateful FNS authentication and optionally accepts
// OAuth access tokens for an explicit set of data routes. It does not enable
// OAuth access to account, administration, sharing or token management APIs.
func RESTOAuthWithConfig(cfg config.OAuthConfig, secretKey string, tokens service.TokenService, users domain.UserRepository) gin.HandlerFunc {
	if !cfg.Enabled || !cfg.REST.Enabled {
		return UserAuthTokenWithConfig(secretKey, tokens)
	}
	verifier := internaloauth.NewJWTVerifier(internaloauth.JWTVerifierConfig{
		Issuer: cfg.Issuer, Audience: cfg.REST.Resource, JWKSURL: cfg.JWKSURL,
	})
	mapping := cfg.SubjectMapping
	mapping.SetDefaults()
	mapper := internaloauth.NewSubjectMapper(users, internaloauth.SubjectMapperConfig{
		Mode: mapping.Mode, EmailClaim: mapping.Claim, FixedUID: mapping.FixedUID,
	})
	return func(c *gin.Context) {
		// Stateful token restrictions (client, vault, IP, UA, revocation) remain intact.
		if ExtractUserAuthToken(c) != "" {
			if user, scope, vaults, dbToken, err := AuthenticateUserToken(c, secretKey, tokens); err == nil {
				c.Set("user_token", user)
				c.Set("scope", scope)
				c.Set("vaults", vaults)
				c.Set("token_issue_type", dbToken.IssueType)
				c.Set("token_client_type", dbToken.ClientType)
				c.Next()
				return
			}
		}
		token := extractOAuthBearerToken(c)
		if token == "" {
			restOAuthChallenge(c, http.StatusUnauthorized, cfg.REST.Resource, "", nil)
			return
		}
		claims, err := verifier.Verify(c.Request.Context(), token)
		if err != nil {
			status, code := http.StatusUnauthorized, "invalid_token"
			if errors.Is(err, internaloauth.ErrInsufficientScope) {
				status, code = http.StatusForbidden, "insufficient_scope"
			}
			restOAuthChallenge(c, status, cfg.REST.Resource, code, nil)
			return
		}
		uid, err := mapper.Map(c.Request.Context(), claims.Raw)
		if err != nil || uid <= 0 {
			restOAuthChallenge(c, http.StatusUnauthorized, cfg.REST.Resource, "invalid_token", nil)
			return
		}
		required := restOAuthScopes(c.Request.Method, c.FullPath())
		if len(required) == 0 || !hasRESTOAuthScopes(claims.Scopes, required) {
			restOAuthChallenge(c, http.StatusForbidden, cfg.REST.Resource, "insufficient_scope", required)
			return
		}
		c.Set("user_token", &pkgapp.UserEntity{UID: uid})
		// Never impersonate a WebGUI login token, regardless of supplied client headers.
		c.Set("token_issue_type", 0)
		c.Set("token_client_type", "oauth")
		c.Set("oauth_scopes", claims.Scopes)
		c.Next()
	}
}

// RESTOAuthHasScope allows static-token requests and enforces delegated scopes for OAuth.
func RESTOAuthHasScope(c *gin.Context, required ...string) bool {
	value, exists := c.Get("oauth_scopes")
	if !exists {
		return true
	}
	scopes, ok := value.([]string)
	return ok && hasRESTOAuthScopes(scopes, required)
}

func hasRESTOAuthScopes(granted, required []string) bool {
	set := make(map[string]bool, len(granted))
	for _, scope := range granted {
		set[scope] = true
	}
	for _, scope := range required {
		if !set[scope] {
			return false
		}
	}
	return true
}

// Exact method/route pairs fail closed when new routes are added. In particular,
// notes:write does not imply notes:read and vaults:read grants no note access.
func restOAuthScopes(method, path string) []string {
	switch method + " " + path {
	case "GET /api/vault":
		return []string{"vaults:read"}
	case "GET /api/note", "GET /api/notes", "GET /api/note/backlinks", "GET /api/note/outlinks", "GET /api/note/history", "GET /api/note/histories", "GET /api/folder/notes":
		return []string{"notes:read"}
	case "DELETE /api/note/recycle-clear", "POST /api/folder":
		return []string{"notes:write"}
	case "POST /api/note", "DELETE /api/note", "PUT /api/note/restore", "POST /api/note/rename", "PATCH /api/note/frontmatter", "POST /api/note/append", "POST /api/note/prepend", "POST /api/note/replace", "PUT /api/note/history/restore":
		// These handlers return note data, including potentially pre-existing content.
		return []string{"notes:read", "notes:write"}
	case "GET /api/file", "GET /api/file/info", "GET /api/files", "GET /api/folder/files":
		return []string{"files:read"}
	case "DELETE /api/file/recycle-clear":
		return []string{"files:write"}
	case "POST /api/file", "DELETE /api/file", "PUT /api/file/restore", "POST /api/file/rename":
		// These handlers return file metadata.
		return []string{"files:read", "files:write"}
	case "GET /api/folder", "GET /api/folders", "GET /api/folder/tree":
		return []string{"notes:read", "files:read"}
	case "DELETE /api/folder":
		return []string{"notes:write", "files:write"}
	default:
		return nil
	}
}

func restOAuthChallenge(c *gin.Context, status int, resource, code string, scopes []string) {
	challenge := `Bearer resource_metadata="` + escapeAuthParam(oauthProtectedResourceMetadataURL(resource)) + `"`
	if code != "" {
		challenge += `, error="` + escapeAuthParam(code) + `"`
	}
	if len(scopes) > 0 {
		challenge += `, scope="` + strings.Join(scopes, " ") + `"`
	}
	c.Header("WWW-Authenticate", challenge)
	c.Header("Cache-Control", "no-store")
	body := gin.H{"error": code}
	if code == "" {
		body = gin.H{"message": "Bearer authentication required"}
	}
	c.AbortWithStatusJSON(status, body)
}
