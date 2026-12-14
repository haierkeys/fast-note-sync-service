package service

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/haierkeys/fast-note-sync-service/internal/config"
	"github.com/haierkeys/fast-note-sync-service/internal/domain"
	domainmocks "github.com/haierkeys/fast-note-sync-service/internal/domain/mocks"
	"github.com/haierkeys/fast-note-sync-service/internal/dto"
	"github.com/haierkeys/fast-note-sync-service/pkg/code"
	"github.com/haierkeys/fast-note-sync-service/pkg/storage"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func boolPtr(v bool) *bool {
	return &v
}

func newTestStorageConfig(savePath string, localEnabled bool) *config.StorageConfig {
	return &config.StorageConfig{
		LocalFS: config.StorageLocalFSConfig{
			IsEnabled:      localEnabled,
			HttpfsIsEnable: boolPtr(false),
			SavePath:       savePath,
		},
		AliyunOSS:    config.StorageBaseConfig{IsEnabled: boolPtr(true)},
		AwsS3:        config.StorageBaseConfig{IsEnabled: boolPtr(true)},
		CloudflareR2: config.StorageBaseConfig{IsEnabled: boolPtr(true)},
		MinIO:        config.StorageBaseConfig{IsEnabled: boolPtr(true)},
		WebDAV:       config.StorageBaseConfig{IsEnabled: boolPtr(true)},
	}
}

func TestStorageService_OptionA_LocalFSAdminRestriction(t *testing.T) {
	saveDir := t.TempDir()
	storageCfg := newTestStorageConfig(saveDir, true)
	repo := new(domainmocks.MockStorageRepository)

	// 1. AdminUID=1: UID 1 sees and can use localfs; UID 2 cannot.
	svcRestricted := NewStorageService(repo, storageCfg, &config.UserConfig{AdminUID: 1})

	typesAdmin, err := svcRestricted.GetEnabledTypes(1)
	require.NoError(t, err)
	assert.Contains(t, typesAdmin, string(storage.LOCAL))

	typesUser, err := svcRestricted.GetEnabledTypes(2)
	require.NoError(t, err)
	assert.NotContains(t, typesUser, string(storage.LOCAL))

	_, err = svcRestricted.CreateOrUpdate(context.Background(), 2, 0, &dto.StoragePostRequest{
		Type:            storage.LOCAL,
		CustomPath:      "backups",
		AccessURLPrefix: "http://localhost",
	})
	assert.ErrorIs(t, err, code.ErrorUserIsNotAdmin)

	err = svcRestricted.Validate(context.Background(), 2, &dto.StoragePostRequest{
		Type:            storage.LOCAL,
		CustomPath:      "backups",
		AccessURLPrefix: "http://localhost",
	})
	assert.ErrorIs(t, err, code.ErrorUserIsNotAdmin)

	// Admin UID=1 succeeds in Validate
	err = svcRestricted.Validate(context.Background(), 1, &dto.StoragePostRequest{
		Type:            storage.LOCAL,
		CustomPath:      "backups",
		AccessURLPrefix: "http://localhost",
	})
	assert.NoError(t, err)

	// 2. AdminUID=0: any authenticated user can use localfs when enabled, scoped under uid
	svcOpen := NewStorageService(repo, storageCfg, &config.UserConfig{AdminUID: 0})
	typesOpen, err := svcOpen.GetEnabledTypes(99)
	require.NoError(t, err)
	assert.Contains(t, typesOpen, string(storage.LOCAL))

	err = svcOpen.Validate(context.Background(), 99, &dto.StoragePostRequest{
		Type:            storage.LOCAL,
		CustomPath:      "backups",
		AccessURLPrefix: "http://localhost",
	})
	assert.NoError(t, err)
	_, statErr := os.Stat(filepath.Join(saveDir, "99", "backups"))
	assert.NoError(t, statErr)
}

func TestStorageService_RejectsPathTraversalCustomPath(t *testing.T) {
	parentDir := t.TempDir()
	saveDir := filepath.Join(parentDir, "uploads")
	repo := new(domainmocks.MockStorageRepository)
	svc := NewStorageService(repo, newTestStorageConfig(saveDir, true), &config.UserConfig{AdminUID: 0})

	evilPaths := []string{
		"../../../../../../root/.ssh/authorized_keys",
		"/etc/cron.d",
		`..\outside`,
		"a/../../b",
	}

	for _, cp := range evilPaths {
		_, err := svc.CreateOrUpdate(context.Background(), 1, 0, &dto.StoragePostRequest{
			Type:            storage.LOCAL,
			CustomPath:      cp,
			AccessURLPrefix: "http://localhost",
		})
		assert.ErrorIs(t, err, code.ErrorInvalidPath, "CreateOrUpdate should reject %q", cp)

		err = svc.Validate(context.Background(), 1, &dto.StoragePostRequest{
			Type:            storage.LOCAL,
			CustomPath:      cp,
			AccessURLPrefix: "http://localhost",
		})
		assert.ErrorIs(t, err, code.ErrorInvalidPath, "Validate should reject %q", cp)
	}

	// Legitimate relative customPath succeeds in CreateOrUpdate
	repo.On("Create", mock.Anything, mock.AnythingOfType("*domain.Storage"), int64(1)).
		Return(&domain.Storage{ID: 1, UID: 1, Type: storage.LOCAL, CustomPath: "notes/backup"}, nil).Once()
	dtoRes, err := svc.CreateOrUpdate(context.Background(), 1, 0, &dto.StoragePostRequest{
		Type:            storage.LOCAL,
		CustomPath:      "notes/backup",
		AccessURLPrefix: "http://localhost",
		IsEnabled:       1,
	})
	require.NoError(t, err)
	assert.Equal(t, "notes/backup", dtoRes.CustomPath)
	repo.AssertExpectations(t)
}
