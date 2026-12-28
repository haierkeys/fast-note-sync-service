package service_test

import (
	"context"
	"testing"

	"github.com/haierkeys/fast-note-sync-service/internal/domain"
	domainmocks "github.com/haierkeys/fast-note-sync-service/internal/domain/mocks"
	"github.com/haierkeys/fast-note-sync-service/internal/dto"
	"github.com/haierkeys/fast-note-sync-service/internal/service"
	servicemocks "github.com/haierkeys/fast-note-sync-service/internal/service/mocks"
	"github.com/haierkeys/fast-note-sync-service/pkg/util"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestSettingService_UpdateCheck_MatchesUTF8AndUTF16NonASCIIHashes(t *testing.T) {
	ctx := context.Background()
	settingRepo := new(domainmocks.MockSettingRepository)
	vaultSvc := new(servicemocks.MockVaultService)
	vaultSvc.On("MustGetID", mock.Anything, int64(1), "v1").Return(int64(10), nil)

	path := ".obsidian/plugins/demo/data.json"
	pathHash := util.EncodeHash32(path)
	content := `{"名称":"中文配置"}`
	utf16Hash := util.EncodeHash32(content)
	utf8Hash := util.EncodeHash32Bytes([]byte(content))
	require.NotEqual(t, utf16Hash, utf8Hash)

	settingRepo.On("GetByPathHash", mock.Anything, pathHash, int64(10), int64(1)).Return(&domain.Setting{
		ID:          7,
		Action:      domain.SettingActionModify,
		Path:        path,
		PathHash:    pathHash,
		Content:     content,
		ContentHash: utf16Hash,
		Mtime:       1700000000000,
	}, nil)

	svc := service.NewSettingService(settingRepo, vaultSvc, nil, nil)
	mode, _, err := svc.UpdateCheck(ctx, 1, &dto.SettingUpdateCheckRequest{
		Vault:       "v1",
		Path:        path,
		PathHash:    pathHash,
		ContentHash: utf8Hash,
		Mtime:       1700000000000,
	})
	require.NoError(t, err)
	assert.Equal(t, "", mode, "UTF-8 byte hash of identical non-ASCII config must not trigger UpdateContent")
	settingRepo.AssertExpectations(t)
}
