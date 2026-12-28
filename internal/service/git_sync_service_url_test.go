package service

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	domainmocks "github.com/haierkeys/fast-note-sync-service/internal/domain/mocks"
	"github.com/haierkeys/fast-note-sync-service/internal/dto"
	"github.com/stretchr/testify/assert"
)

func TestValidateRepoURL_PrivateHosts(t *testing.T) {
	tests := []struct {
		name    string
		url     string
		allowed []string
		wantErr bool
	}{
		{"private IP is blocked by default", "http://192.168.1.10:3000/u/r.git", nil, true},
		{"localhost is blocked by default", "http://localhost:3000/u/r.git", nil, true},
		{"public IP needs no entry", "https://1.1.1.1/u/r.git", nil, false},

		{"IP entry", "http://192.168.1.10:3000/u/r.git", []string{"192.168.1.10"}, false},
		{"IP entry allows only that IP", "http://192.168.1.11:3000/u/r.git", []string{"192.168.1.10"}, true},
		{"CIDR entry", "http://10.0.5.7/u/r.git", []string{"10.0.5.0/24"}, false},
		{"CIDR entry allows only that range", "http://10.0.6.7/u/r.git", []string{"10.0.5.0/24"}, true},
		{"IPv6 entry", "http://[fd00::10]:3000/u/r.git", []string{"fd00::/8"}, false},
		{"hostname entry ignores case", "http://LocalHost:3000/u/r.git", []string{" localhost "}, false},
		{"hostname entry allows only that name", "http://localhost:3000/u/r.git", []string{"gitea"}, true},
		{"hostname entry does not match a suffix", "http://127.0.0.1/u/r.git", []string{"0.0.1"}, true},
		{"private range does not include cloud metadata", "http://169.254.169.254/u/r.git", []string{"192.168.0.0/16"}, true},
		{"empty entry allows nothing", "http://192.168.1.10/u/r.git", []string{""}, true},

		{"entry does not allow other protocols", "file://192.168.1.10/r.git", []string{"192.168.1.10"}, true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateRepoURL(tt.url, tt.allowed)
			assert.Equal(t, tt.wantErr, err != nil, "error: %v", err)
		})
	}
}

// The setting must reach the "check connection" call that users run from the WebGUI.
func TestGitSyncService_Validate_UsesAllowedPrivateHosts(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		http.NotFound(w, r)
	}))
	defer server.Close()

	svc := newTestGitSyncService(new(domainmocks.MockGitSyncRepository))
	params := &dto.GitSyncValidateRequest{RepoURL: server.URL + "/u/r.git"}

	assert.Error(t, svc.Validate(context.Background(), params))
	assert.Zero(t, requests, "a blocked host must not be contacted")

	svc.gitConf.AllowedPrivateHosts = []string{"127.0.0.1"}
	assert.Error(t, svc.Validate(context.Background(), params))
	assert.NotZero(t, requests, "an allowed host must be contacted")
}
