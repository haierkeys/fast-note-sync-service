package api_router

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/haierkeys/fast-note-sync-service/internal/app"
	"github.com/haierkeys/fast-note-sync-service/internal/service"
	"github.com/haierkeys/fast-note-sync-service/pkg/code"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func newHealthTestContext() (*gin.Context, *httptest.ResponseRecorder) {
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	req := httptest.NewRequest("GET", "/api/health", nil)
	c.Request = req
	return c, w
}

func TestHealthHandler_Check_Success(t *testing.T) {
	// Use in-memory SQLite for health check test
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatalf("failed to connect database: %v", err)
	}

	testApp := app.NewTestApp(nil, db)
	handler := NewHealthHandler(testApp)
	c, w := newHealthTestContext()

	handler.Check(c)

	assert.Equal(t, http.StatusOK, w.Code)
	assertResponseCode(t, w, code.Success.Code())

	assert.Contains(t, w.Body.String(), `"status":"healthy"`)
	assert.Contains(t, w.Body.String(), `"database":"connected"`)
}

func TestHealthHandler_DatabaseFailureAndAdvisoryHistory(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	health := service.NewHealthService(t.TempDir(), nil)
	require.NoError(t, health.Start())
	handler := NewHealthHandler(app.NewTestApp(&app.Services{HealthService: health}, db))

	c, w := newHealthTestContext()
	handler.Check(c)
	assertResponseCode(t, w, code.Success.Code())
	assert.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	assert.Contains(t, w.Body.String(), `"events":[]`)

	sqlDB, err := db.DB()
	require.NoError(t, err)
	require.NoError(t, sqlDB.Close())
	for range 2 {
		c, w = newHealthTestContext()
		handler.Check(c)
		assertResponseCode(t, w, code.Failed.Code())
		assert.Contains(t, w.Body.String(), `"database":"error"`)
		assert.Contains(t, w.Body.String(), `"status":"risk"`)
		assert.Contains(t, w.Body.String(), `"type":"database_error"`)
		assert.NotContains(t, w.Body.String(), "database is closed")
	}
	assert.Len(t, health.Snapshot().Events, 1)
}

func TestHealthHandler_CancelledRequestIsNotDatabaseFailure(t *testing.T) {
	health := service.NewHealthService(t.TempDir(), nil)
	require.NoError(t, health.Start())
	handler := NewHealthHandler(app.NewTestApp(&app.Services{HealthService: health}))
	c, _ := newHealthTestContext()
	ctx, cancel := context.WithCancel(c.Request.Context())
	cancel()
	c.Request = c.Request.WithContext(ctx)
	handler.Check(c)
	assert.Empty(t, health.Snapshot().Events)
}

func TestHealthHandler_AdvisoriesIndependentOfLiveReadiness(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })
	dir := t.TempDir()
	require.NoError(t, service.NewHealthService(dir, nil).Start())
	health := service.NewHealthService(dir, nil)
	require.NoError(t, health.Start())
	handler := NewHealthHandler(app.NewTestApp(&app.Services{HealthService: health}, db))

	c, w := newHealthTestContext()
	handler.Check(c)
	assertResponseCode(t, w, code.Success.Code())
	body := w.Body.String()
	assert.Contains(t, body, `"status":"healthy"`)
	assert.Contains(t, body, `"status":"risk"`)
	assert.Contains(t, body, `"type":"unclean_shutdown"`)
}
