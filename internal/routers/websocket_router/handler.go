// Package websocket_router provides WebSocket router handlers
// Package websocket_router 提供 WebSocket 路由处理器
package websocket_router

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/haierkeys/fast-note-sync-service/internal/app"
	pkgapp "github.com/haierkeys/fast-note-sync-service/pkg/app"
	"github.com/haierkeys/fast-note-sync-service/pkg/code"
	"github.com/haierkeys/fast-note-sync-service/pkg/logger"
	"github.com/haierkeys/fast-note-sync-service/pkg/util"
	"go.uber.org/zap"
)

// WSHandler WebSocket base Handler struct, encapsulates App Container
// All WebSocket Handlers should embed this struct to gain dependency injection capability
// WSHandler WebSocket 基础 Handler 结构体，封装 App Container
// 所有 WebSocket Handler 都应该嵌入此结构体以获得依赖注入能力
type WSHandler struct {
	App *app.App
}

// NewWSHandler creates WebSocket base Handler instance
// NewWSHandler 创建 WebSocket 基础 Handler 实例
func NewWSHandler(a *app.App) *WSHandler {
	return &WSHandler{App: a}
}

// logError records error log, including Trace ID
// Directly use WebsocketClient.TraceID field, avoiding fetching from potentially invalid HTTP context
// logError 记录错误日志，包含 Trace ID
// 直接使用 WebsocketClient.TraceID 字段，避免从可能失效的 HTTP context 获取
func (h *WSHandler) logError(c *pkgapp.WebsocketClient, method string, err error) {
	traceID := ""
	if c != nil {
		traceID = c.TraceID
	}

	// If connection closed error and context canceled, downgrade log level
	// 如果是连接关闭导致的错误且 context 已取消，降级日志级别
	if isNetworkClosedError(err) && c != nil && c.Context().Err() != nil {
		h.logDebug(c, method, zap.Error(err))
		return
	}

	h.App.Logger().Error(method,
		zap.Error(err),
		zap.String("traceId", traceID),
	)
}

// logDebug records debug log, including Trace ID
// logDebug 记录调试日志，包含 Trace ID
func (h *WSHandler) logDebug(c *pkgapp.WebsocketClient, method string, fields ...zap.Field) {
	traceID := ""
	if c != nil {
		traceID = c.TraceID
	}
	allFields := append([]zap.Field{zap.String("traceId", traceID)}, fields...)
	h.App.Logger().Debug(method, allFields...)
}

// logInfo records info log, including Trace ID
// Directly use WebsocketClient.TraceID field, avoiding fetching from potentially invalid HTTP context
// logInfo 记录信息日志，包含 Trace ID
// 直接使用 WebsocketClient.TraceID 字段，避免从可能失效的 HTTP context 获取
func (h *WSHandler) logInfo(c *pkgapp.WebsocketClient, method string, fields ...zap.Field) {
	traceID := ""
	if c != nil {
		traceID = c.TraceID
	}
	allFields := append([]zap.Field{zap.String("traceId", traceID)}, fields...)
	h.App.Logger().Info(method, allFields...)
}

// logWarn records warning log, including Trace ID
// Directly use WebsocketClient.TraceID field, avoiding fetching from potentially invalid HTTP context
// logWarn 记录警告日志，包含 Trace ID
// 直接使用 WebsocketClient.TraceID 字段，避免从可能失效的 HTTP context 获取
func (h *WSHandler) logWarn(c *pkgapp.WebsocketClient, method string, fields ...zap.Field) {
	traceID := ""
	if c != nil {
		traceID = c.TraceID
	}
	allFields := append([]zap.Field{zap.String("traceId", traceID)}, fields...)
	h.App.Logger().Warn(method, allFields...)
}

// extractMsgMeta extracts context/vault/path from raw WebSocket JSON payload for error tracing.
// extractMsgMeta 从原始 WebSocket JSON 载荷中提取 context/vault/path，用于错误定位。
func extractMsgMeta(data []byte) (msgCtx, vault, path string) {
	if len(data) == 0 {
		return
	}
	var meta struct {
		Context string `json:"context"`
		Vault   string `json:"vault"`
		Path    string `json:"path"`
	}
	_ = json.Unmarshal(data, &meta) // Ignore error; unrecognized fields are simply empty // 忽略错误，未识别字段为空即可
	return meta.Context, meta.Vault, meta.Path
}

// respondError unified error response method
// Records error log and sends error response with Details to client
// respondError 统一错误响应方法
// 记录错误日志并发送包含 Details 的错误响应给客户端
func (h *WSHandler) respondError(c *pkgapp.WebsocketClient, codeErr *code.Code, err error, method string, msg ...*pkgapp.WebSocketMessage) {
	h.logError(c, method, err)

	// 若传入了 msg，则自动提取请求元数据并附加到错误响应中。
	if len(msg) > 0 && msg[0] != nil {
		m := msg[0]
		msgCtx, vault, path := extractMsgMeta(m.Data)
		if cErr, ok := err.(*code.Code); ok {
			enriched := cErr
			if msgCtx != "" {
				enriched = enriched.WithContext(msgCtx)
			}
			if vault != "" {
				enriched = enriched.WithVault(vault)
			}
			if path != "" {
				enriched = enriched.WithPath(path)
			}
			c.ToResponse(enriched, m.Type)
			return
		}
		enriched := codeErr.WithDetails(err.Error())
		if msgCtx != "" {
			enriched = enriched.WithContext(msgCtx)
		}
		if vault != "" {
			enriched = enriched.WithVault(vault)
		}
		if path != "" {
			enriched = enriched.WithPath(path)
		}
		c.ToResponse(enriched, m.Type)
		return
	}

	// Original logic (backward compatible) // 原有逻辑（向后兼容）
	if cErr, ok := err.(*code.Code); ok {
		c.ToResponse(cErr)
		return
	}
	c.ToResponse(codeErr.WithDetails(err.Error()))
}

// respondErrorWithData unified error response method with data
// Records error log and sends error response with Details and Data to client
// respondErrorWithData 带数据的统一错误响应方法
// 记录错误日志并发送包含 Details 和 Data 的错误响应给客户端
func (h *WSHandler) respondErrorWithData(c *pkgapp.WebsocketClient, codeErr *code.Code, err error, data interface{}, method string, msg ...*pkgapp.WebSocketMessage) {
	h.logError(c, method, err)

	// 若传入了 msg，则自动提取请求元数据并附加到错误响应中。
	if len(msg) > 0 && msg[0] != nil {
		m := msg[0]
		msgCtx, vault, path := extractMsgMeta(m.Data)
		enriched := codeErr.WithData(data)
		if msgCtx != "" {
			enriched = enriched.WithContext(msgCtx)
		}
		if vault != "" {
			enriched = enriched.WithVault(vault)
		}
		if path != "" {
			enriched = enriched.WithPath(path)
		}
		c.ToResponse(enriched, m.Type)
		return
	}

	// Original logic (backward compatible) // 原有逻辑（向后兼容）
	c.ToResponse(codeErr.WithDetails(err.Error()).WithData(data))
}

// rejectsSystemJunk reports whether a WebSocket write entry point should reject
// this path: the switch is on and the path points at an OS junk file. Only
// create/overwrite entry points and rename targets may call this; delete,
// restore and read handlers must not, so junk entries already stored stay
// readable and deletable.
// rejectsSystemJunk 返回 WebSocket 写入口是否应拒收该路径：开关开启且路径指向系统
// 垃圾文件。只有新建/覆盖入口与改名目标路径可以调用；删除、恢复与读取处理器不得
// 调用，以保证库里已有的垃圾条目仍可读取和删除。
func (h *WSHandler) rejectsSystemJunk(path string) bool {
	if h == nil || h.App == nil {
		return false
	}
	return systemJunkRejected(h.App.Config(), path)
}

// requestUpload decides whether a sync comparison may ask the client to upload
// this path (see shouldRequestUpload). Nil-safe like rejectsSystemJunk.
// requestUpload 决定同步比对是否可以要求客户端上传该路径（见 shouldRequestUpload）。
// 与 rejectsSystemJunk 一样 nil 安全。
func (h *WSHandler) requestUpload(path string) bool {
	if h == nil || h.App == nil {
		return true
	}
	return shouldRequestUpload(h.App.Config(), path)
}

// systemJunkRejected is the nil-safe core of rejectsSystemJunk: a nil config
// (App built without one) keeps the feature off.
// systemJunkRejected 是 rejectsSystemJunk 的 nil 安全核心：nil 配置（未经配置构造的
// App）保持功能关闭。
func systemJunkRejected(cfg *app.AppConfig, path string) bool {
	return cfg != nil && cfg.App.SyncExcludeSystemJunkEnabled() && util.IsSystemJunkFile(path)
}

// shouldRequestUpload decides whether a sync comparison may ask the client to upload
// a path. It is the single decision used by every "request upload" site in the note,
// file and setting sync loops, both when the server lacks the entry and when both
// sides hold it with the client copy newer. Normal files are always requested; a junk
// path is only skipped while the switch is on. Download, mtime-sync and delete
// decisions never go through here, so those paths are untouched.
// shouldRequestUpload 决定同步比对是否可以要求客户端上传某个路径。它是笔记、附件、
// 配置三个同步循环中所有「要求上传」位置共用的唯一判定，覆盖「服务端没有该条目」
// 与「双端都有但客户端版本更新」两种情况。正常文件始终照常要求上传；垃圾路径只在
// 开关开启时跳过。下发、mtime 同步与删除的判定不经过这里，这些路径不受影响。
func shouldRequestUpload(cfg *app.AppConfig, path string) bool {
	return !systemJunkRejected(cfg, path)
}

// syncBothSidesAction is what a sync comparison does with an entry that exists on
// both sides with differing content. The direction itself is decided by the caller
// (the note, file and setting loops compare mtimes slightly differently); this
// function only decides the "client copy is newer" outcome, so that a junk entry
// is never requested and never registered for merge, while server-newer delivery
// is unaffected.
// syncBothSidesAction 是同步比对对「双端都有但内容不同」条目的处理。方向本身由调用方判定
// （笔记、附件、配置三个循环比较 mtime 的方式略有差异）；本函数只决定「客户端版本更新」
// 这一结果，使垃圾条目既不被要求上传、也不登记合并，而服务端更新时的下发不受影响。
type syncBothSidesAction int

const (
	syncBothSidesDeliver       syncBothSidesAction = iota // server copy wins: deliver to client
	syncBothSidesRequestUpload                            // client copy wins: ask client to upload
	syncBothSidesSkip                                     // client copy wins but the path is filtered out
)

// bothSidesAction returns the action for an entry held on both sides with differing
// content. clientNewer is the caller's existing direction check (true when the client
// copy should replace the server copy). When the server copy wins the result is always
// Deliver, whatever the switch says; junk filtering applies only to the upload side.
// bothSidesAction 返回「双端都有但内容不同」条目的处理动作。clientNewer 是调用方既有的方向
// 判断（为 true 表示应以客户端副本覆盖服务端副本）。服务端副本胜出时始终返回 Deliver，
// 与开关无关；垃圾过滤只作用于上传方向。
func bothSidesAction(cfg *app.AppConfig, path string, clientNewer bool) syncBothSidesAction {
	if !clientNewer {
		return syncBothSidesDeliver
	}
	if !shouldRequestUpload(cfg, path) {
		return syncBothSidesSkip
	}
	return syncBothSidesRequestUpload
}

// requestUploadBothSides is the both-sides form of requestUpload: it reports whether
// the comparison may ask the client to upload after the caller has already established
// that the client copy is newer. Shared by the note, file and setting loops so the
// decision is testable without a full application stack.
// requestUploadBothSides 是 requestUpload 在「双端都有」情形下的形式：调用方已判定客户端副本
// 更新之后，用它决定是否可以要求客户端上传。笔记、附件、配置三个循环共用，使该决策无需
// 完整应用栈即可测试。
func (h *WSHandler) requestUploadBothSides(path string) bool {
	if h == nil || h.App == nil {
		return true
	}
	return bothSidesAction(h.App.Config(), path, true) == syncBothSidesRequestUpload
}

// respondSystemJunk rejects a junk write with the existing invalid-path code and
// echoes the raw path in data.path. The plugin's generic error branch releases the
// concurrency slot for any error carrying data.path (observed in the upstream plugin
// source; not exercised end-to-end here). Sent as plain JSON (no action) so the payload
// shape is identical for JSON and Protobuf clients.
// respondSystemJunk 用既有非法路径错误码拒收垃圾写入，并在 data.path 回显原始路径。
// 插件的通用错误分支会对任何带 data.path 的错误释放并发名额（来自阅读上游插件
// 源码，此处未做端到端实测）。以纯 JSON（不带 action）发送，JSON 与 Protobuf
// 客户端看到的载荷形状一致。
func (h *WSHandler) respondSystemJunk(c *pkgapp.WebsocketClient, path string) {
	h.App.Logger().Info("websocket write rejected: system junk file",
		zap.String(logger.FieldTraceID, c.TraceID),
		zap.Int64(logger.FieldUID, c.User.UID),
		zap.String(logger.FieldPath, path))
	c.ToResponse(code.ErrorInvalidPath.
		WithDetails("system junk file is not synced").
		WithData(map[string]string{"path": path}))
}

// GetTraceID retrieves Trace ID from WebSocket client
// Directly use WebsocketClient.TraceID field, avoiding fetching from potentially invalid HTTP context
// GetTraceID 从 WebSocket 客户端获取 Trace ID
// 直接使用 WebsocketClient.TraceID 字段，避免从可能失效的 HTTP context 获取
func GetTraceID(c *pkgapp.WebsocketClient) string {
	if c == nil {
		return ""
	}
	return c.TraceID
}

// LogErrorWithLogger records error log, including Trace ID (uses injected logger)
// LogErrorWithLogger 记录错误日志，包含 Trace ID（使用注入的 logger）
func LogErrorWithLogger(logger *zap.Logger, c *pkgapp.WebsocketClient, method string, err error) {
	traceID := GetTraceID(c)

	// If connection closed error and context canceled, downgrade log level
	// 如果是连接关闭导致的错误且 context 已取消，降级日志级别
	if isNetworkClosedError(err) && c != nil && c.Context().Err() != nil {
		allFields := []zap.Field{zap.String("traceId", traceID), zap.Error(err)}
		logger.Debug(method, allFields...)
		return
	}

	logger.Error(method,
		zap.Error(err),
		zap.String("traceId", traceID),
	)
}

// LogInfoWithLogger records info log, including Trace ID (uses injected logger)
// LogInfoWithLogger 记录信息日志，包含 Trace ID（使用注入的 logger）
func LogInfoWithLogger(logger *zap.Logger, c *pkgapp.WebsocketClient, method string, fields ...zap.Field) {
	traceID := GetTraceID(c)
	allFields := append([]zap.Field{zap.String("traceId", traceID)}, fields...)
	logger.Info(method, allFields...)
}

// LogWarnWithLogger records warning log, including Trace ID (uses injected logger)
// LogWarnWithLogger 记录警告日志，包含 Trace ID（使用注入的 logger）
func LogWarnWithLogger(logger *zap.Logger, c *pkgapp.WebsocketClient, method string, fields ...zap.Field) {
	traceID := GetTraceID(c)
	allFields := append([]zap.Field{zap.String("traceId", traceID)}, fields...)
	logger.Warn(method, allFields...)
}

// isNetworkClosedError checks if the error is related to network closure
// isNetworkClosedError 检查是否为网络关闭相关的错误
func isNetworkClosedError(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "use of closed network connection") ||
		strings.Contains(msg, "connection reset by peer") ||
		strings.Contains(msg, "broken pipe") ||
		err == context.Canceled
}
