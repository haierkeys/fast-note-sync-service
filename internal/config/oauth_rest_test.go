package config

import (
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
	"testing"
)

func TestRESTOAuthConfig(t *testing.T) {
	valid := OAuthConfig{Enabled: true, Resource: "https://notes.example/api/mcp", Issuer: "https://issuer.example", JWKSURL: "https://issuer.example/jwks", AuthorizationServers: []string{"https://issuer.example"}, REST: RESTOAuthConfig{Enabled: true, Resource: "https://notes.example/api"}}
	require.NoError(t, valid.Validate())
	for _, resource := range []string{"", "/api", "http://notes.example/api", "https://notes.example", "https://u:p@notes.example/api", "https://notes.example/api?q=1", "https://notes.example/api?", "https://:443/api", "https://notes.example/api#fragment", "https://notes.example/api/mcp", "https://other.example/api/mcp/", "https://notes.example/a/../api", "https://notes.example/api//nested"} {
		t.Run(resource, func(t *testing.T) { cfg := valid; cfg.REST.Resource = resource; require.Error(t, cfg.Validate()) })
	}
	cfg := valid
	cfg.Audience = []string{valid.REST.Resource}
	require.Error(t, cfg.Validate())
	cfg = valid
	cfg.Enabled = false
	require.Error(t, cfg.Validate())
	cfg = OAuthConfig{}
	require.NoError(t, cfg.Validate())
	var decoded OAuthConfig
	require.NoError(t, yaml.Unmarshal([]byte("enabled: true\nrest:\n  enabled: true\n  resource: https://notes.example/api\n"), &decoded))
	decoded.Normalize()
	require.True(t, decoded.REST.Enabled)
	require.Equal(t, "https://notes.example/api", decoded.REST.Resource)
}
