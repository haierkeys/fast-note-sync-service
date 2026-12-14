package service

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/haierkeys/fast-note-sync-service/internal/config"
	"github.com/haierkeys/fast-note-sync-service/internal/domain"
	"github.com/haierkeys/fast-note-sync-service/internal/dto"
	"github.com/haierkeys/fast-note-sync-service/pkg/code"
	"github.com/haierkeys/fast-note-sync-service/pkg/storage"
	"github.com/haierkeys/fast-note-sync-service/pkg/timex"
	"github.com/haierkeys/fast-note-sync-service/pkg/util"
	"gorm.io/gorm"
)

// StorageService defines the business service interface for Storage
// StorageService 定义存储业务服务接口
type StorageService interface {
	// CreateOrUpdate creates or updates a storage configuration
	// CreateOrUpdate 创建或更新存储配置
	CreateOrUpdate(ctx context.Context, uid int64, id int64, storageDTO *dto.StoragePostRequest) (*dto.StorageDTO, error)

	// Get retrieves storage configuration by ID
	// Get 获取存储配置
	Get(ctx context.Context, uid int64, id int64) (*dto.StorageDTO, error)

	// List retrieves storage configuration list for current user
	// List 获取当前用户的存储配置列表
	List(ctx context.Context, uid int64) ([]*dto.StorageDTO, error)

	// Delete deletes storage configuration
	// Delete 删除存储配置
	Delete(ctx context.Context, uid int64, id int64) error

	// GetEnabledTypes returns list of enabled storage types for the given user
	// GetEnabledTypes 获取指定用户可用的存储类型列表
	GetEnabledTypes(uid int64) ([]string, error)

	// Validate verifies storage connectivity by sending and deleting a test file
	// Validate 通过发送测试文件并删除来验证存储连通性
	Validate(ctx context.Context, uid int64, req *dto.StoragePostRequest) error
}

type storageService struct {
	repo       domain.StorageRepository // Storage repository // 存储仓库
	config     *config.StorageConfig    // Storage configuration // 存储配置
	userConfig *config.UserConfig       // User configuration (admin UID restriction) // 用户配置（管理员 UID 限制）
}

// NewStorageService creates StorageService instance
// NewStorageService 创建 StorageService 实例
func NewStorageService(repo domain.StorageRepository, config *config.StorageConfig, userConfig *config.UserConfig) StorageService {
	return &storageService{repo: repo, config: config, userConfig: userConfig}
}

func (s *storageService) domainToDTO(m *domain.Storage) *dto.StorageDTO {
	if m == nil {
		return nil
	}
	return &dto.StorageDTO{
		ID:              m.ID,
		UID:             m.UID,
		Type:            m.Type,
		Endpoint:        m.Endpoint,
		Region:          m.Region,
		AccountID:       m.AccountID,
		BucketName:      m.BucketName,
		AccessKeyID:     m.AccessKeyID,
		AccessKeySecret: m.AccessKeySecret,
		CustomPath:      m.CustomPath,
		AccessURLPrefix: m.AccessURLPrefix,
		User:            m.User,
		Password:        m.Password,
		IsEnabled:       m.IsEnabled,
		IsDeleted:       m.IsDeleted,
		CreatedAt:       timex.Time(m.CreatedAt),
		UpdatedAt:       timex.Time(m.UpdatedAt),
	}
}

func (s *storageService) dtoToDomain(d *dto.StorageDTO) *domain.Storage {
	if d == nil {
		return nil
	}
	return &domain.Storage{
		ID:              d.ID,
		UID:             d.UID,
		Type:            d.Type,
		Endpoint:        d.Endpoint,
		Region:          d.Region,
		AccountID:       d.AccountID,
		BucketName:      d.BucketName,
		AccessKeyID:     d.AccessKeyID,
		AccessKeySecret: d.AccessKeySecret,
		CustomPath:      d.CustomPath,
		AccessURLPrefix: d.AccessURLPrefix,
		User:            d.User,
		Password:        d.Password,
		IsEnabled:       d.IsEnabled,
		IsDeleted:       d.IsDeleted,
	}
}

func (s *storageService) postRequestToDomain(req *dto.StoragePostRequest) *domain.Storage {
	if req == nil {
		return nil
	}
	return &domain.Storage{
		ID:              req.ID,
		Type:            req.Type,
		Endpoint:        req.Endpoint,
		Region:          req.Region,
		AccountID:       req.AccountID,
		BucketName:      req.BucketName,
		AccessKeyID:     req.AccessKeyID,
		AccessKeySecret: req.AccessKeySecret,
		CustomPath:      req.CustomPath,
		AccessURLPrefix: req.AccessURLPrefix,
		User:            req.User,
		Password:        req.Password,
		IsEnabled:       req.IsEnabled == 1,
	}
}

func (s *storageService) CreateOrUpdate(ctx context.Context, uid int64, id int64, req *dto.StoragePostRequest) (*dto.StorageDTO, error) {
	// Validate storage type availability and admin restriction for localfs
	// 验证存储类型可用性及 localfs 的管理员限制
	typeName := req.Type
	if !s.isStorageTypeEnabled(typeName) {
		return nil, code.ErrorStorageTypeDisabled
	}
	if storage.Type(typeName) == storage.LOCAL && !s.canUseLocalFS(uid) {
		return nil, code.ErrorUserIsNotAdmin
	}
	if err := validateStorageCustomPath(typeName, req.CustomPath); err != nil {
		return nil, err
	}

	storage := s.postRequestToDomain(req)
	storage.UID = uid

	var result *domain.Storage
	var err error

	if id > 0 {
		// Update existing storage configuration
		// 更新现有存储配置
		storage.ID = id
		result, err = s.repo.Update(ctx, storage, uid)
	} else {
		// Create new storage configuration
		// 创建新存储配置
		result, err = s.repo.Create(ctx, storage, uid)
	}

	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, code.ErrorStorageNotFound
		}
		return nil, code.ErrorDBQuery.WithDetails(err.Error())
	}

	return s.domainToDTO(result), nil
}

func (s *storageService) Get(ctx context.Context, uid int64, id int64) (*dto.StorageDTO, error) {
	result, err := s.repo.GetByID(ctx, id, uid)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, code.ErrorStorageNotFound
		}
		return nil, code.ErrorDBQuery.WithDetails(err.Error())
	}
	return s.domainToDTO(result), nil
}

func (s *storageService) List(ctx context.Context, uid int64) ([]*dto.StorageDTO, error) {
	results, err := s.repo.List(ctx, uid)
	if err != nil {
		return nil, code.ErrorDBQuery.WithDetails(err.Error())
	}

	dtos := make([]*dto.StorageDTO, 0, len(results))
	for _, r := range results {
		dtos = append(dtos, s.domainToDTO(r))
	}
	return dtos, nil
}

func (s *storageService) Delete(ctx context.Context, uid int64, id int64) error {
	err := s.repo.Delete(ctx, id, uid)
	if err != nil {
		return code.ErrorDBQuery.WithDetails(err.Error())
	}
	return nil
}

func (s *storageService) GetEnabledTypes(uid int64) ([]string, error) {
	var types []string
	if s.canUseLocalFS(uid) {
		types = append(types, string(storage.LOCAL))
	}
	if *s.config.AliyunOSS.IsEnabled {
		types = append(types, string(storage.OSS))
	}
	if *s.config.AwsS3.IsEnabled {
		types = append(types, string(storage.S3))
	}
	if *s.config.CloudflareR2.IsEnabled {
		types = append(types, string(storage.R2))
	}
	if *s.config.MinIO.IsEnabled {
		types = append(types, string(storage.MinIO))
	}
	if *s.config.WebDAV.IsEnabled {
		types = append(types, string(storage.WebDAV))
	}
	return types, nil
}

// canUseLocalFS checks whether the given user is allowed to use localfs storage (Option A).
// When AdminUID > 0, localfs is restricted to the administrator; when AdminUID == 0,
// any authenticated user can use it when LocalFS is enabled (still confined within SavePath).
// canUseLocalFS 检查指定用户是否有权使用 localfs 存储（方案 A）。
// 当 AdminUID > 0 时仅管理员可使用；当 AdminUID == 0 时按 LocalFS.IsEnabled 允许用户使用（仍受目录牢笼限制）。
func (s *storageService) canUseLocalFS(uid int64) bool {
	if s.config == nil || !s.config.LocalFS.IsEnabled {
		return false
	}
	if s.userConfig != nil && s.userConfig.AdminUID > 0 && uid != int64(s.userConfig.AdminUID) {
		return false
	}
	return true
}

// validateStorageCustomPath checks that CustomPath contains no directory traversal or unsafe characters.
// validateStorageCustomPath 校验 CustomPath 不包含目录穿越或不安全字符。
func validateStorageCustomPath(storageType, customPath string) error {
	if customPath == "" {
		return nil
	}
	if storage.Type(storageType) == storage.LOCAL {
		if !util.ValidateSafeRelPath(customPath) {
			return code.ErrorInvalidPath
		}
		return nil
	}
	trimmed := strings.Trim(customPath, "/")
	if trimmed == "" {
		return nil
	}
	if !util.ValidateSafeRelPath(trimmed) {
		return code.ErrorInvalidPath
	}
	return nil
}

func (s *storageService) isStorageTypeEnabled(t string) bool {
	switch storage.Type(t) {
	case storage.LOCAL:
		return s.config.LocalFS.IsEnabled
	case storage.OSS:
		return *s.config.AliyunOSS.IsEnabled
	case storage.S3:
		return *s.config.AwsS3.IsEnabled
	case storage.R2:
		return *s.config.CloudflareR2.IsEnabled
	case storage.MinIO:
		return *s.config.MinIO.IsEnabled
	case storage.WebDAV:
		return *s.config.WebDAV.IsEnabled
	default:
		return false
	}
}

func (s *storageService) Validate(ctx context.Context, uid int64, req *dto.StoragePostRequest) error {
	if !s.isStorageTypeEnabled(req.Type) {
		return code.ErrorStorageTypeDisabled
	}
	if storage.Type(req.Type) == storage.LOCAL && !s.canUseLocalFS(uid) {
		return code.ErrorUserIsNotAdmin
	}
	if err := validateStorageCustomPath(req.Type, req.CustomPath); err != nil {
		return err
	}

	customPath := req.CustomPath
	if storage.Type(req.Type) == storage.LOCAL {
		if uid <= 0 {
			return code.ErrorNotUserAuthToken
		}
		// Scope validation write test inside the user's own subdirectory.
		// 将 localfs 连通性测试写入限制在用户自己的子目录中。
		customPath = path.Join(strconv.FormatInt(uid, 10), customPath)
	}

	sConfig := &storage.Config{
		Type:            req.Type,
		CustomPath:      customPath,
		Endpoint:        req.Endpoint,
		Region:          req.Region,
		BucketName:      req.BucketName,
		AccessKeyID:     req.AccessKeyID,
		AccessKeySecret: req.AccessKeySecret,
		AccountID:       req.AccountID,
		User:            req.User,
		Password:        req.Password,
		SavePath:        s.config.LocalFS.SavePath,
	}

	client, err := storage.NewClient(sConfig)
	if err != nil {
		return code.ErrorStorageValidateFailed.WithDetails(err.Error())
	}

	// Send test file
	// 发送测试文件
	testFile := fmt.Sprintf(".fast-note-test-%s", uuid.New().String()[:8])
	if _, err := client.SendContent(testFile, []byte("ok"), time.Now()); err != nil {
		return code.ErrorStorageValidateFailed.WithDetails(err.Error())
	}

	// Delete test file
	// 删除测试文件
	if err := client.Delete(testFile); err != nil {
		return code.ErrorStorageValidateFailed.WithDetails(err.Error())
	}

	return nil
}

var _ StorageService = (*storageService)(nil)
