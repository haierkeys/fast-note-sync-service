package api_router

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/go-playground/locales/en"
	ut "github.com/go-playground/universal-translator"
	"github.com/haierkeys/fast-note-sync-service/internal/app"
	"github.com/haierkeys/fast-note-sync-service/internal/domain"
	"github.com/haierkeys/fast-note-sync-service/internal/dto"
	"github.com/haierkeys/fast-note-sync-service/internal/service"
	svcmocks "github.com/haierkeys/fast-note-sync-service/internal/service/mocks"
	pkgapp "github.com/haierkeys/fast-note-sync-service/pkg/app"
	"github.com/haierkeys/fast-note-sync-service/pkg/code"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
)

type stubSyncLogListService struct {
	mock.Mock
}

var _ service.SyncLogService = (*stubSyncLogListService)(nil)

func (s *stubSyncLogListService) Log(int64, int64, domain.SyncLogType, domain.SyncLogAction, string, string, string, string, string, string, int64) {
}

func (s *stubSyncLogListService) List(ctx context.Context, uid int64, vaultID int64, logType, action, keyword string, page, pageSize int) ([]*dto.SyncLogDTO, int64, error) {
	args := s.Called(ctx, uid, vaultID, logType, action, keyword, page, pageSize)
	if args.Get(0) == nil {
		return nil, 0, args.Error(2)
	}
	return args.Get(0).([]*dto.SyncLogDTO), args.Get(1).(int64), args.Error(2)
}

func (s *stubSyncLogListService) CleanupByTime(context.Context, int64) error { return nil }
func (s *stubSyncLogListService) Shutdown(context.Context) error             { return nil }

func newSyncLogTestContext(target string, uid int64, allowedVaults string) (*gin.Context, *httptest.ResponseRecorder) {
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, target, nil)

	enLocale := en.New()
	uni := ut.New(enLocale, enLocale)
	trans, _ := uni.GetTranslator("en")
	c.Set("trans", trans)

	if uid > 0 {
		c.Set("user_token", &pkgapp.UserEntity{UID: uid})
	}
	if allowedVaults != "" {
		c.Set("vaults", allowedVaults)
	}
	return c, w
}

func TestSyncLogHandler_List_ForwardsKeywordAndScope(t *testing.T) {
	vaultSvc := new(svcmocks.MockVaultService)
	syncLogSvc := new(stubSyncLogListService)

	vaultSvc.On("MustGetID", mock.Anything, int64(5), "MyVault").Return(int64(12), nil)
	syncLogSvc.On("List", mock.Anything, int64(5), int64(12), "note", "modify", "A%_!", 2, 10).
		Return([]*dto.SyncLogDTO{{VaultID: 12, Path: "a%_!.md", ClientName: "Laptop"}}, int64(1), nil)

	handler := NewSyncLogHandler(app.NewTestApp(&app.Services{
		VaultService:   vaultSvc,
		SyncLogService: syncLogSvc,
	}))

	q := url.Values{}
	q.Set("vault", "MyVault")
	q.Set("type", "note")
	q.Set("action", "modify")
	q.Set("keyword", "A%_!")
	q.Set("page", "2")
	q.Set("pageSize", "10")

	c, w := newSyncLogTestContext("/api/sync-logs?"+q.Encode(), 5, "")
	handler.List(c)

	assert.Equal(t, http.StatusOK, w.Code)
	assertResponseCode(t, w, code.Success.Code())
	vaultSvc.AssertExpectations(t)
	syncLogSvc.AssertExpectations(t)
}

func TestSyncLogHandler_List_KeywordMaxLengthBound(t *testing.T) {
	t.Run("accepts 200-character keyword", func(t *testing.T) {
		syncLogSvc := new(stubSyncLogListService)
		kw := strings.Repeat("a", 200)
		syncLogSvc.On("List", mock.Anything, int64(5), int64(0), "", "", kw, 1, 10).
			Return([]*dto.SyncLogDTO{}, int64(0), nil)

		handler := NewSyncLogHandler(app.NewTestApp(&app.Services{
			SyncLogService: syncLogSvc,
		}))

		c, w := newSyncLogTestContext("/api/sync-logs?keyword="+kw, 5, "")
		handler.List(c)

		assert.Equal(t, http.StatusOK, w.Code)
		assertResponseCode(t, w, code.Success.Code())
		syncLogSvc.AssertExpectations(t)
	})

	t.Run("rejects keyword exceeding 200 characters", func(t *testing.T) {
		syncLogSvc := new(stubSyncLogListService)
		kw := strings.Repeat("a", 201)

		handler := NewSyncLogHandler(app.NewTestApp(&app.Services{
			SyncLogService: syncLogSvc,
		}))

		c, w := newSyncLogTestContext("/api/sync-logs?keyword="+kw, 5, "")
		handler.List(c)

		assert.Equal(t, http.StatusOK, w.Code)
		assertResponseCode(t, w, code.ErrorInvalidParams.Code())
		syncLogSvc.AssertNotCalled(t, "List", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything)
	})
}

func TestSyncLogHandler_List_RestrictedTokenRequiresAllowedVault(t *testing.T) {
	vaultSvc := new(svcmocks.MockVaultService)
	syncLogSvc := new(stubSyncLogListService)
	handler := NewSyncLogHandler(app.NewTestApp(&app.Services{
		VaultService:   vaultSvc,
		SyncLogService: syncLogSvc,
	}))

	// Omitting vault on a vault-restricted token is denied.
	c1, w1 := newSyncLogTestContext("/api/sync-logs", 5, "AllowedVault")
	handler.List(c1)
	assert.Equal(t, http.StatusOK, w1.Code)
	assertResponseCode(t, w1, code.ErrorAuthTokenScopeRestricted.Code())

	// Querying a vault outside the token scope is denied.
	c2, w2 := newSyncLogTestContext("/api/sync-logs?vault=OtherVault", 5, "AllowedVault")
	handler.List(c2)
	assert.Equal(t, http.StatusOK, w2.Code)
	assertResponseCode(t, w2, code.ErrorAuthTokenScopeRestricted.Code())

	syncLogSvc.AssertNotCalled(t, "List", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything)
}
