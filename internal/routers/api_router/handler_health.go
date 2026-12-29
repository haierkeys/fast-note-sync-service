// Package api_router provides HTTP API router handlers
// Package api_router 提供 HTTP API 路由处理器
package api_router

import (
	"context"
	"time"

	"github.com/haierkeys/fast-note-sync-service/internal/app"
	"github.com/haierkeys/fast-note-sync-service/internal/dto"
	pkgapp "github.com/haierkeys/fast-note-sync-service/pkg/app"
	"github.com/haierkeys/fast-note-sync-service/pkg/code"

	"github.com/gin-gonic/gin"
)

// HealthHandler health check handler
// HealthHandler 健康检查处理器
type HealthHandler struct {
	*Handler
}

// NewHealthHandler creates health check handler instance
// NewHealthHandler 创建健康检查处理器实例
func NewHealthHandler(a *app.App) *HealthHandler {
	return &HealthHandler{Handler: NewHandler(a)}
}

// HealthResponse health check response
// HealthResponse 健康检查响应
type HealthResponse struct {
	Status   string  `json:"status"`   // "healthy" or "unhealthy" // "healthy" 或 "unhealthy"
	Version  string  `json:"version"`  // Service version number // 服务版本号
	Uptime   float64 `json:"uptime"`   // Uptime (seconds) // 运行时间（秒）
	Database string  `json:"database"` // "connected" or "error" // "connected" 或 "error"
}

// HealthReadinessResponse adds the optional diagnostic snapshot to the standard health response.
// HealthReadinessResponse 在标准健康响应中附加可选的诊断快照。
type HealthReadinessResponse struct {
	HealthResponse
	Integrity *dto.HealthIntegrityDTO `json:"integrity,omitempty"`
}

// Check health check interface
// @Summary Health check
// @Description Check service health status, including database connection
// @Tags System
// @Produce json
// @Success 200 {object} HealthReadinessResponse
// @Router /api/health [get]
func (h *HealthHandler) Check(c *gin.Context) {
	response := HealthResponse{
		Status:   "healthy",
		Version:  h.App.Version().Version,
		Uptime:   time.Since(h.App.StartTime).Seconds(),
		Database: "connected",
	}

	// Raw alone only builds a statement. Execute a bounded read before reporting success.
	// 实际执行限时查询，避免只构造语句就报告数据库可用。
	c.Header("Cache-Control", "no-store")
	ctx, cancel := context.WithTimeout(c.Request.Context(), 2*time.Second)
	defer cancel()
	connected := false
	if h.App.DB != nil {
		if db, err := h.App.DB.DB(); err == nil {
			var one int
			connected = db.QueryRowContext(ctx, "SELECT 1").Scan(&one) == nil && one == 1
		}
	}
	result := HealthReadinessResponse{HealthResponse: response}
	if h.App.Services != nil && h.App.HealthService != nil {
		// A caller disconnect is not a database outage.
		// 请求方断开连接不应被记录为数据库异常。
		if !connected && c.Request.Context().Err() == nil && !h.App.IsShuttingDown() {
			h.App.HealthService.RecordDatabaseError()
		}
		result.Integrity = h.App.HealthService.Snapshot()
	}
	if !connected {
		result.Status = "unhealthy"
		result.Database = "error"
		pkgapp.NewResponse(c).ToResponse(code.Failed.WithData(result))
		return
	}
	pkgapp.NewResponse(c).ToResponse(code.Success.WithData(result))
}
