package api_router

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"testing"

	"github.com/haierkeys/fast-note-sync-service/internal/app"
	"github.com/haierkeys/fast-note-sync-service/internal/config"
	"github.com/haierkeys/fast-note-sync-service/internal/dao"
	"github.com/haierkeys/fast-note-sync-service/internal/dto"
	"github.com/haierkeys/fast-note-sync-service/internal/service"
	"github.com/haierkeys/fast-note-sync-service/internal/service/mocks"
	pkgapp "github.com/haierkeys/fast-note-sync-service/pkg/app"
	"github.com/haierkeys/fast-note-sync-service/pkg/code"
	"github.com/haierkeys/fast-note-sync-service/pkg/util"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func TestSettingHistoryRetentionAndConditionalRestore(t *testing.T) {
	t.Chdir(t.TempDir())
	ctx := context.Background()
	require.NoError(t, os.MkdirAll("storage/database", 0755))
	cfg := &config.DatabaseConfig{Type: "sqlite", Path: "storage/database/test.db", EnableWriteQueue: util.Ptr(false)}
	db, err := gorm.Open(sqlite.Open(cfg.Path), &gorm.Config{})
	require.NoError(t, err)
	d := dao.New(db, ctx, dao.WithConfig(cfg), dao.WithUserDatabaseConfig(cfg), dao.WithLogger(zap.NewNop()), dao.WithBleveManager(dao.NewBleveManager(util.Ptr(false), nil, zap.NewNop())))
	t.Cleanup(func() { _ = d.CloseAll() })
	v := new(mocks.MockVaultService)
	v.On("MustGetID", mock.Anything, int64(1), "v").Return(int64(9), nil)
	v.On("MustGetID", mock.Anything, int64(1), "other").Return(int64(10), nil)
	sc := &service.ServiceConfig{}
	sc.App.HistoryKeepVersions = util.Ptr(1)
	svc := service.NewSettingService(dao.NewSettingRepository(d), v, nil, sc)
	histories := svc.(service.SettingHistoryService)
	commit := svc.(service.ResourceCommitService).CommitResource
	path := ".obsidian/插件/data.json"
	base := "absent"
	write := func(i int, content string) {
		r, err := commit(ctx, 1, &dto.NoteModifyOrCreateRequest{Vault: "v", Path: path, PathHash: util.EncodeHash32(path), Content: content, ContentHash: util.EncodeHash32Bytes([]byte(content)), Ctime: 1, Mtime: int64(i), ClientOpID: fmt.Sprintf("op-%d", i), BaseHash: base}, "")
		require.NoError(t, err)
		base = r.Revision
	}
	list := func(count int) []*dto.SettingHistoryNoContentDTO {
		rows, total, err := histories.Histories(ctx, 1, &dto.SettingHistoryListRequest{Vault: "v", Path: path}, &pkgapp.Pager{Page: 1, PageSize: 30})
		require.NoError(t, err)
		require.EqualValues(t, count, total)
		require.Len(t, rows, count)
		return rows
	}
	for i := 1; i <= 10; i++ {
		write(i, fmt.Sprintf("版本%d", i))
	}
	write(11, "版本10")
	rows := list(8)
	require.EqualValues(t, 10, rows[0].Version)
	h, err := histories.History(ctx, 1, "v", rows[2].ID)
	require.NoError(t, err)
	require.Equal(t, "版本8", h.Content)
	require.Equal(t, base, h.BaseHash)
	_, err = histories.History(ctx, 1, "other", h.ID)
	require.Error(t, err)
	cur, err := svc.Get(ctx, 1, &dto.SettingGetRequest{Vault: "v", Path: path})
	require.NoError(t, err)
	require.Equal(t, base, cur.Revision)
	handler := NewSettingHandler(app.NewTestApp(&app.Services{SettingService: svc}), nil)
	c, w := newAdminTestContext("GET", fmt.Sprintf("/api/setting/history?vault=v&id=%d", h.ID), "", 1)
	c.Set("vaults", "other")
	handler.History(c)
	assertResponseCode(t, w, code.ErrorAuthTokenScopeRestricted.Code())
	c, w = newAdminTestContext("GET", fmt.Sprintf("/api/setting/history?vault=v&id=%d", h.ID), "", 1)
	handler.History(c)
	assertResponseCode(t, w, code.Success.Code())
	require.Contains(t, w.Body.String(), base)
	req := &dto.SettingHistoryRestoreRequest{Vault: "v", HistoryID: h.ID, BaseHash: base, ClientOpID: "restore-1"}
	body, err := json.Marshal(req)
	require.NoError(t, err)
	c, w = newAdminTestContext("PUT", "/api/setting/history/restore", string(body), 1)
	c.Set("scope", "p:rest c:* f:config_r")
	handler.RestoreHistory(c)
	assertResponseCode(t, w, code.ErrorAuthTokenScopeRestricted.Code())
	sc.App.SettingHistoryEnabled = util.Ptr(false)
	write(12, "版本12")
	list(8)
	_, err = histories.RestoreHistory(ctx, 1, req)
	require.ErrorIs(t, err, code.ErrorSyncConflict)
	sc.App.SettingHistoryEnabled = util.Ptr(true)
	sc.App.SettingHistoryKeepVersions = util.Ptr(0)
	req.BaseHash = base
	body, err = json.Marshal(req)
	require.NoError(t, err)
	c, w = newAdminTestContext("PUT", "/api/setting/history/restore", string(body), 1)
	handler.RestoreHistory(c)
	assertResponseCode(t, w, code.Success.Code())
	cur, err = svc.Get(ctx, 1, &dto.SettingGetRequest{Vault: "v", Path: path})
	require.NoError(t, err)
	require.Equal(t, h.Content, cur.Content)
	list(9)
	sc.App.SettingHistoryKeepVersions = util.Ptr(2)
	_, _, err = svc.ModifyOrCreate(ctx, 1, &dto.SettingModifyOrCreateRequest{Vault: "v", Path: path, PathHash: util.EncodeHash32(path), Content: "legacy", ContentHash: util.EncodeHash32("legacy"), Mtime: 14, Ctime: 1}, false)
	require.NoError(t, err)
	list(2)
}

func TestAdminRejectsNegativeSettingHistoryRetention(t *testing.T) {
	h, _, _ := newTestAdminHandler()
	c, w := newAdminTestContext("POST", "/api/admin/config", `{"settingHistoryKeepVersions":-1}`, 1)
	h.UpdateConfig(c)
	assertResponseCode(t, w, code.ErrorInvalidParams.Code())
}
