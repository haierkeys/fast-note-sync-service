package mcp_router

import (
	"context"
	"net/http/httptest"
	"testing"
)

func TestOAuthToolBoundaries(t *testing.T) {
	static := context.Background()
	if err := denyOAuthVaultManagement(static); err != nil {
		t.Fatal(err)
	}
	if err := checkOAuthToolScopes(static, "files:write"); err != nil {
		t.Fatal(err)
	}
	oauth := context.WithValue(static, "oauth_scopes", []string{"notes:read", "notes:write"})
	if err := denyOAuthVaultManagement(oauth); err == nil {
		t.Fatal("OAuth vault management allowed")
	}
	required := []string{"notes:read", "notes:write", "files:read", "files:write"}
	if err := checkOAuthToolScopes(oauth, required...); err == nil {
		t.Fatal("folder deletion allowed without file scopes")
	}
	full := context.WithValue(static, "oauth_scopes", required)
	if err := checkOAuthToolScopes(full, required...); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", "/api/mcp", nil).WithContext(oauth)
	propagated := contextWithMCPRequestInfo(context.Background(), req, nil)
	if err := denyOAuthVaultManagement(propagated); err == nil {
		t.Fatal("OAuth identity lost during transport")
	}
	if err := checkOAuthToolScopes(propagated, required...); err == nil {
		t.Fatal("OAuth scopes lost during transport")
	}
}
