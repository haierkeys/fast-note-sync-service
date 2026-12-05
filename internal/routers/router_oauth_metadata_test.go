package routers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/haierkeys/fast-note-sync-service/internal/config"
)

func TestOAuthMetadataRoutes_Output(t *testing.T) {
	gin.SetMode(gin.TestMode)

	r := gin.New()
	registerOAuthMetadataRoutesWithConfig(r, config.OAuthConfig{
		Enabled:              true,
		Resource:             "https://notes.example.test/api/mcp",
		AuthorizationServers: []string{"https://auth.example.test"},
		JWKSURL:              "https://auth.example.test/jwks.json",
		ScopesSupported:      []string{"notes:read", "files:read"},
		ResourceName:         "Fast Note Sync MCP",
	})

	for _, path := range []string{
		"/.well-known/oauth-protected-resource",
		"/.well-known/oauth-protected-resource/api/mcp",
	} {
		t.Run(path, func(t *testing.T) {
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, path, nil)
			r.ServeHTTP(w, req)

			if w.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200, body=%s", w.Code, w.Body.String())
			}
			if got := w.Header().Get("Content-Type"); got != "application/json" {
				t.Fatalf("Content-Type = %q, want application/json", got)
			}

			var body struct {
				Resource             string   `json:"resource"`
				AuthorizationServers []string `json:"authorization_servers"`
				JWKSURI              string   `json:"jwks_uri"`
				ScopesSupported      []string `json:"scopes_supported"`
				ResourceName         string   `json:"resource_name"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
				t.Fatalf("Unmarshal() error = %v", err)
			}
			if body.Resource != "https://notes.example.test/api/mcp" {
				t.Fatalf("resource = %q", body.Resource)
			}
			if len(body.AuthorizationServers) != 1 || body.AuthorizationServers[0] != "https://auth.example.test" {
				t.Fatalf("authorization_servers = %#v", body.AuthorizationServers)
			}
			if body.JWKSURI != "https://auth.example.test/jwks.json" {
				t.Fatalf("jwks_uri = %q", body.JWKSURI)
			}
			if len(body.ScopesSupported) != 2 || body.ScopesSupported[0] != "notes:read" || body.ScopesSupported[1] != "files:read" {
				t.Fatalf("scopes_supported = %#v", body.ScopesSupported)
			}
			if body.ResourceName != "Fast Note Sync MCP" {
				t.Fatalf("resource_name = %q", body.ResourceName)
			}
		})
	}
}

func TestOAuthMetadataRoutes_DefaultFNSScopeAdvertisesScopes(t *testing.T) {
	gin.SetMode(gin.TestMode)

	r := gin.New()
	registerOAuthMetadataRoutesWithConfig(r, config.OAuthConfig{
		Enabled:              true,
		Resource:             "https://notes.example.test/api/mcp",
		AuthorizationServers: []string{"https://auth.example.test"},
		JWKSURL:              "https://auth.example.test/jwks.json",
		ScopesSupported:      []string{"notes:read"},
		DefaultFNSScope:      "p:mcp c:* f:*",
	})

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/.well-known/oauth-protected-resource/api/mcp", nil)
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200, body=%s", w.Code, w.Body.String())
	}

	var body struct {
		ScopesSupported []string `json:"scopes_supported"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("Unmarshal() error = %v", err)
	}
	if len(body.ScopesSupported) != 1 || body.ScopesSupported[0] != "notes:read" {
		t.Fatalf("scopes_supported = %#v, want notes:read", body.ScopesSupported)
	}
}

func TestOAuthMetadataRoutes_Disabled(t *testing.T) {
	gin.SetMode(gin.TestMode)

	r := gin.New()
	registerOAuthMetadataRoutesWithConfig(r, config.OAuthConfig{})

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/.well-known/oauth-protected-resource", nil)
	r.ServeHTTP(w, req)

	if w.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", w.Code)
	}
}

func TestOAuthMetadataRoutes_RESTResource(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cfg := config.OAuthConfig{
		Enabled: true, Resource: "https://notes.example/api/mcp",
		REST:                 config.RESTOAuthConfig{Enabled: true, Resource: "https://notes.example/api"},
		AuthorizationServers: []string{"https://issuer.example"}, JWKSURL: "https://issuer.example/jwks",
		DefaultFNSScope: "p:mcp c:* f:*",
	}
	r := gin.New()
	registerOAuthMetadataRoutesWithConfig(r, cfg)
	for _, tt := range []struct {
		path, resource string
		count          int
	}{
		{"/.well-known/oauth-protected-resource/api", cfg.REST.Resource, 5},
		{"/.well-known/oauth-protected-resource/api/mcp", cfg.Resource, 0},
		{"/.well-known/oauth-protected-resource", cfg.Resource, 0},
	} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("GET", tt.path, nil))
		if w.Code != 200 {
			t.Fatalf("%s: status %d: %s", tt.path, w.Code, w.Body.String())
		}
		var body struct {
			Resource string   `json:"resource"`
			Scopes   []string `json:"scopes_supported"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if body.Resource != tt.resource || len(body.Scopes) != tt.count {
			t.Fatalf("%s: unexpected metadata %+v", tt.path, body)
		}
	}
	cfg.REST.Enabled = false
	r = gin.New()
	registerOAuthMetadataRoutesWithConfig(r, cfg)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest("GET", "/.well-known/oauth-protected-resource/api", nil))
	if w.Code != 404 {
		t.Fatalf("disabled REST metadata: %d", w.Code)
	}
}

func TestOAuthMetadataRoutes_RESTProxyPrefix(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cfg := config.OAuthConfig{
		Enabled: true, Resource: "https://notes.example/notes/api/mcp",
		REST:   config.RESTOAuthConfig{Enabled: true, Resource: "https://notes.example/notes/api/"},
		Issuer: "https://issuer.example", JWKSURL: "https://issuer.example/jwks",
		AuthorizationServers: []string{"https://issuer.example"},
	}
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	r := gin.New()
	registerOAuthMetadataRoutesWithConfig(r, cfg)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest("GET", "/.well-known/oauth-protected-resource/notes/api", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("metadata status %d: %s", w.Code, w.Body.String())
	}
	var body struct {
		Resource string `json:"resource"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Resource != cfg.REST.Resource {
		t.Fatalf("resource = %q, want exact configured resource %q", body.Resource, cfg.REST.Resource)
	}
}
