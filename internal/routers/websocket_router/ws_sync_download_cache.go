package websocket_router

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/haierkeys/fast-note-sync-service/internal/dto"
	pkgapp "github.com/haierkeys/fast-note-sync-service/pkg/app"
	"github.com/haierkeys/fast-note-sync-service/pkg/code"
	"github.com/haierkeys/fast-note-sync-service/pkg/logger"
	"github.com/haierkeys/fast-note-sync-service/pkg/util"
	"github.com/haierkeys/fast-note-sync-service/pkg/workerpool"
	"go.uber.org/zap"
)

// syncDownloadEntry 单个类型的分页下载缓存条目
// key 格式："{uid}_{context}_{type}"，例如 "1_uuid-xxx_note"、"1_uuid-xxx_file"
type syncDownloadEntry struct {
	mu           sync.Mutex            // 互斥锁保护并发读取与翻页
	UID          int64                 // 用户 ID，用于多用户缓存隔离
	Context      string                // 同步上下文
	TypeName     string                // 同步类型 "note" | "file" | "setting" | "folder"
	Vault        string                // 仓库名称
	MessageQueue []dto.WSQueuedMessage // 待发送的全部明细队列
	PageSize     int                   // 每页大小

	// SentPage/AckedPage/Window 是下行窗口流水线的状态机（同步流水线设计 §4.2），
	// 替代旧版 CurrentPage 的"发送游标"单一角色。
	// SentPage/AckedPage/Window form the download window pipeline state machine
	// (sync pipeline design §4.2), replacing the old CurrentPage's single "send cursor" role.
	SentPage  int // 已发出的页数，即下一待发页码 (0-indexed) // number of pages sent so far = next page index to send
	AckedPage int // 已确认处理完的最高连续页 + 1，初始 0 // highest confirmed contiguous page + 1, initial 0
	Window    int // 本连接协商的 W_down；0 = stop-and-wait（回滚开关） // negotiated W_down for this connection; 0 = stop-and-wait (rollback switch)

	UpdatedAt   time.Time       // 更新时间（需在 mu 保护下读写）
	ConnDone    <-chan struct{} // 绑定的 WebSocket 连接关闭信号（取自 c.Context().Done()）；连接存活期间不受 TTL 驱逐
	completedAt time.Time       // 末页已发送且之前各页已确认，短期保留以应答重复 ACK

	// FillContent 可选：当消息队列中携带了未填充正文的笔记（WSQueuedMessage.NoteID != 0）时，
	// 由构造 entry 的一方（ws_note.go）注入的按需读取函数。sendSyncPage 在发送某一页前，
	// 仅为该页内需要填充正文的消息并发调用它，避免把全部待发笔记正文一次性物化进内存。
	// FillContent optional: when the queue carries notes whose content hasn't been filled in
	// yet (WSQueuedMessage.NoteID != 0), the entry constructor (ws_note.go) injects this
	// on-demand reader. sendSyncPage calls it concurrently, but only for the page about to be
	// sent, avoiding materializing every pending note's content in memory at once.
	FillContent func(ctx context.Context, noteID int64) (string, error)
}

// totalPages returns the number of pages MessageQueue splits into at PageSize.
// totalPages 返回 MessageQueue 按 PageSize 切分后的总页数。
func (e *syncDownloadEntry) totalPages() int {
	if e.PageSize <= 0 {
		return 0
	}
	return (len(e.MessageQueue) + e.PageSize - 1) / e.PageSize
}

// isCompleted reports whether the entry has finished the ACK protocol (tombstone state).
// Safe for concurrent use.
func (e *syncDownloadEntry) isCompleted() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return !e.completedAt.IsZero()
}

// isConnClosedLocked checks whether the bound connection has closed.
// Returns false when ConnDone is nil (no connection bound). Caller should hold e.mu or only read immutable ConnDone.
func (e *syncDownloadEntry) isConnClosed() bool {
	if e.ConnDone == nil {
		return false
	}
	select {
	case <-e.ConnDone:
		return true
	default:
		return false
	}
}

// connDoneChan returns c.Context().Done() safely, or nil if c/WsCtx is nil.
func connDoneChan(c *pkgapp.WebsocketClient) <-chan struct{} {
	if c == nil || c.WsCtx == nil {
		return nil
	}
	return c.Context().Done()
}

// noteContentFillPool 是用于分页发送前按需回填笔记正文的小并发 worker pool，
// 并发度限制在个位数，避免大批量笔记回填时把磁盘 IO 打成突发洪峰。
// noteContentFillPool is a small worker pool used to lazily fill note content right
// before a page is sent. Concurrency is capped in the low single digits to avoid
// bursting disk IO when a large batch of notes needs to be filled.
var noteContentFillPool = workerpool.New(&workerpool.Config{MaxWorkers: 6, QueueSize: 256}, nil)

var syncDownloadCacheMap sync.Map

const (
	syncDownloadCacheTTL     = 10 * time.Minute
	syncDownloadCompletedTTL = 60 * time.Second
)

func init() {
	go func() {
		for {
			time.Sleep(1 * time.Minute)
			cleanupExpiredDownloadEntries(time.Now())
		}
	}()
}

// cleanupExpiredDownloadEntries sweeps syncDownloadCacheMap safely under each entry's mutex:
//   - Completed tombstone entries are removed after syncDownloadCompletedTTL (60s) or once ConnDone closes.
//   - Active entries bound to a live connection (ConnDone != nil && open) retain the upstream max idle cap (#498).
//   - Active entries whose bound connection has closed are cleaned up promptly.
//   - Unbound entries (ConnDone == nil) fall back to syncDownloadCacheTTL (10m).
func syncDownloadExpired(e *syncDownloadEntry, now time.Time) bool {
	idle := now.Sub(e.UpdatedAt)
	if idle > syncDownloadCacheMaxIdle {
		return true
	}
	if idle <= syncDownloadCacheTTL {
		return false
	}
	if e.ConnDone == nil {
		return true
	}
	select {
	case <-e.ConnDone:
		return true // 连接已关闭 / connection closed
	default:
		return false // 连接仍在，客户端可能仍在处理当前页 / still connected, client may still be processing the page
	}
}

const syncDownloadCacheMaxIdle = 24 * time.Hour

func cleanupExpiredDownloadEntries(now time.Time) {
	syncDownloadCacheMap.Range(func(k, v interface{}) bool {
		entry := v.(*syncDownloadEntry)
		entry.mu.Lock()
		completedAt := entry.completedAt
		expired := syncDownloadExpired(entry, now)
		connDone := entry.ConnDone
		connClosed := entry.isConnClosed()
		entry.mu.Unlock()

		if !completedAt.IsZero() {
			if now.Sub(completedAt) > syncDownloadCompletedTTL || (connDone != nil && connClosed) {
				syncDownloadCacheMap.Delete(k)
			}
			return true
		}

		if expired || connClosed {
			syncDownloadCacheMap.Delete(k)
		}
		return true
	})
}

func syncDownloadKey(uid int64, context, typeName string) string {
	return fmt.Sprintf("%d_%s_%s", uid, context, typeName)
}

func syncDownloadGet(uid int64, context, typeName string) (*syncDownloadEntry, bool) {
	key := syncDownloadKey(uid, context, typeName)
	val, ok := syncDownloadCacheMap.Load(key)
	if !ok {
		return nil, false
	}
	return val.(*syncDownloadEntry), true
}

func syncDownloadStore(uid int64, context, typeName string, entry *syncDownloadEntry) {
	key := syncDownloadKey(uid, context, typeName)
	entry.mu.Lock()
	entry.UID = uid
	entry.UpdatedAt = time.Now()
	entry.mu.Unlock()
	syncDownloadCacheMap.Store(key, entry)
}

func syncDownloadDelete(uid int64, context, typeName string) {
	key := syncDownloadKey(uid, context, typeName)
	syncDownloadCacheMap.Delete(key)
}

// syncDownloadDropStale 在同一连接发起同一类型的新一轮同步时，删除该连接该类型其他 context 的
// 旧下行条目：新一轮已取代旧轮，旧条目的后续页不会再被 ACK，只会驻留到连接关闭或 24h 上限。
// 连接身份按 ConnDone（连接的 WsCtx.Done()）比较；done 为 nil 时无法识别连接，不做清理。
// syncDownloadDropStale drops this connection's older download entries of the same type (other
// contexts) when a new sync round starts: the new round supersedes them, so their remaining pages
// will never be ACKed and would otherwise linger until the connection closes or the 24h cap.
// The connection is identified by ConnDone (the connection's WsCtx.Done()); a nil done means the
// connection cannot be identified, so nothing is dropped.
func syncDownloadDropStale(done <-chan struct{}, typeName, context string) {
	if done == nil {
		return
	}
	syncDownloadCacheMap.Range(func(k, v interface{}) bool {
		e := v.(*syncDownloadEntry)
		if e.ConnDone == done && e.TypeName == typeName && e.Context != context {
			syncDownloadCacheMap.Delete(k)
		}
		return true
	})
}

// handleSyncPageAckNotFound 记录找不到分页缓存的下行 ACK，并刻意不回任何消息。
// 不能回 XxxSyncEnd{LastTime: 0} 兜底：多页窗口下，前面的页确认可能晚于末页发出（末页发出后
// 条目立即删除）才到达，此时回一条同 context 的假 SyncEnd 会被客户端当成本轮结束，把本轮真实
// lastTime 覆盖为 0，下一轮从 0 全量重拉；而 context 已失效时客户端会忽略旧轮消息。不回包也不会
// 造成死循环：客户端按 15s 重发 ACK，并由同步停滞看门狗结束本轮重新协商。
// handleSyncPageAckNotFound logs a page ACK whose download entry is gone and deliberately sends
// nothing back. Replying with a synthetic XxxSyncEnd{LastTime: 0} is unsafe: with a multi-page
// window an ACK for an earlier page can arrive after the last page was sent (which deletes the
// entry immediately); a same-context fake SyncEnd then overwrites the client's real round
// watermark with 0, forcing a full re-pull next round. Silent return cannot loop forever: the
// client resends the ACK every 15s and its sync-stall watchdog ends and renegotiates the round.
func handleSyncPageAckNotFound(log *zap.Logger, label, traceID, context string) {
	log.Warn(label+": sync download entry not found",
		zap.String(logger.FieldTraceID, traceID),
		zap.String("context", context))
}

func pageActionForType(typeName string) (WebSocketSendAction, bool) {
	switch typeName {
	case "note":
		return NoteSyncPage, true
	case "file":
		return FileSyncPage, true
	case "setting":
		return SettingSyncPage, true
	case "folder":
		return FolderSyncPage, true
	default:
		return "", false
	}
}

// sendTerminalSyncPage sends an empty terminal sync page (TotalCount=0, IsLast=true)
// carrying vault and context so clients break out of the 15s ACK retry loop cleanly (#498).
func sendTerminalSyncPage(c *pkgapp.WebsocketClient, typeName, vault, msgCtx string, pageIndex, pageSize int) {
	if c == nil {
		return
	}
	pageAction, ok := pageActionForType(typeName)
	if !ok {
		return
	}
	if pageIndex < 0 {
		pageIndex = 0
	}
	if pageSize <= 0 {
		pageSize = 50
	}
	resp := code.Success.WithData(dto.SyncPageMessage{
		PageIndex:  pageIndex,
		PageSize:   pageSize,
		TotalCount: 0,
		IsLast:     true,
	})
	if c.ProtoVersion >= 2 {
		resp = envelopePageIndex(resp, pageIndex)
	}
	resp = resp.WithVault(vault).WithContext(msgCtx)
	c.ToResponse(resp, string(pageAction))
}

// sendTerminalSyncPageFunc is a test seam over sendTerminalSyncPage. Production code never reassigns it.
var sendTerminalSyncPageFunc = sendTerminalSyncPage

// pump 推进下行窗口（同步流水线设计 §4.2）：在窗口允许的范围内尽量多发送尚未发出的页。
// Window=0（stop-and-wait）时 max(Window,1)=1，循环每次调用最多发一页，与 3.5.x 前逐页行为
// 逐消息等价。末页不需要 ACK，但所有在途的非末页都确认之后才能释放队列。调用前必须持有 entry.mu。
func pump(c *pkgapp.WebsocketClient, entry *syncDownloadEntry) {
	window := entry.Window
	if window < 1 {
		window = 1
	}
	total := entry.totalPages()
	for entry.SentPage < total && entry.SentPage < entry.AckedPage+window {
		isLast := sendSyncPageFunc(c, entry)
		entry.SentPage++
		entry.UpdatedAt = time.Now()
		if isLast {
			break
		}
	}
	// A normal ACK also calls pump when the window has already sent every page.
	// Keep the queue replayable until the client confirms all non-final pages.
	if total > 0 && entry.SentPage == total && entry.AckedPage >= total-1 {
		if c != nil && c.ProtoVersion < 2 {
			syncDownloadCacheMap.CompareAndDelete(syncDownloadKey(entry.UID, entry.Context, entry.TypeName), entry)
		}
		entry.completedAt = time.Now()
		entry.MessageQueue = nil
		entry.FillContent = nil
	}
}

// sendSyncPageFunc is a seam over sendSyncPage: pump() calls through this package-level var
// instead of the function directly, so tests can swap in a fake that records SentPage/isLast
// without needing a live WebsocketClient/gws.Conn to actually write frames to.
var sendSyncPageFunc = sendSyncPage

// envelopePageIndex 把内部 0-based 页码映射为信封线上值：线上值 = 内部页码 + 1（1-based）。
// 原因：WSResponse.pageIndex 是 proto3 非 optional int32，第 0 页若按 0-based 上线，pb 编码下
// 零值不落线，客户端解码得 0——与非分页消息（同样解码得 0）无法区分，C3 的
// 「pageIndex === undefined → 退回旧路径」选路会把第 0 页误判为非分页消息。改为 1-based 后：
// 线上值 0/缺省 = 非分页消息，线上值 n>0 = 内部第 n-1 页。仅信封线上值做此偏移，服务端内部
// SentPage/AckedPage 以及客户端→服务端的 PageAck.pageIndex 请求字段全部保持 0-based 不变。
func envelopePageIndex(c2 *code.Code, page int) *code.Code {
	return c2.WithPageIndex(page + 1)
}

// prepareSyncPageMessages extracts the slice for `page`, lazily backfills note content via
// noteContentFillPool (with synchronous fallback if the pool is full/closed), drops any record
// whose content backfill failed or violates the non-empty content invariant (#522), and returns
// the exact messages to send along with isLast. Caller must hold entry.mu.
func prepareSyncPageMessages(ctx context.Context, entry *syncDownloadEntry, page int) (toSend []dto.WSQueuedMessage, isLast bool) {
	if ctx == nil {
		ctx = context.Background()
	}
	start := page * entry.PageSize
	if start >= len(entry.MessageQueue) {
		return nil, true
	}
	end := start + entry.PageSize
	if end > len(entry.MessageQueue) {
		end = len(entry.MessageQueue)
	}

	rawChunk := entry.MessageQueue[start:end]
	isLast = end == len(entry.MessageQueue)

	// Work on a copy so entry.MessageQueue stays intact on retransmit and failed entries can be filtered cleanly.
	pageMsgs := make([]dto.WSQueuedMessage, len(rawChunk))
	copy(pageMsgs, rawChunk)
	failed := make([]bool, len(pageMsgs))

	// 按需回填本页内尚未填充正文的笔记消息，用后即可被后续 GC 回收，
	// 而不是在 doNoteSync 阶段就把全部待发笔记正文一次性物化进内存。
	if entry.FillContent != nil {
		var wg sync.WaitGroup
		for i := range pageMsgs {
			if pageMsgs[i].NoteID == 0 {
				continue
			}
			idx := i
			noteID := pageMsgs[idx].NoteID
			wg.Add(1)
			go func() {
				defer wg.Done()

				type fillResult struct {
					content string
					err     error
				}
				resCh := make(chan fillResult, 1)
				submitErr := noteContentFillPool.Submit(ctx, func(taskCtx context.Context) error {
					content, err := entry.FillContent(taskCtx, noteID)
					resCh <- fillResult{content: content, err: err}
					return err
				})

				var content string
				var fillErr error
				if errors.Is(submitErr, workerpool.ErrWorkerPoolFull) || errors.Is(submitErr, workerpool.ErrWorkerPoolClosed) {
					// Pool is saturated or closed (task was not enqueued): execute synchronously
					content, fillErr = entry.FillContent(ctx, noteID)
				} else if submitErr != nil {
					fillErr = submitErr
				} else {
					res := <-resCh
					content, fillErr = res.content, res.err
				}

				if fillErr != nil {
					failed[idx] = true
					var notePath string
					if m, ok := pageMsgs[idx].Data.(dto.NoteSyncModifyMessage); ok {
						notePath = m.Path
					} else if mPtr, ok := pageMsgs[idx].Data.(*dto.NoteSyncModifyMessage); ok && mPtr != nil {
						notePath = mPtr.Path
					}
					zap.L().Error("sendSyncPage: failed to fill note content, excluding item to prevent empty overwrite",
						zap.Int64("uid", entry.UID),
						zap.String("vault", entry.Vault),
						zap.Int64("noteID", noteID),
						zap.String("path", notePath),
						zap.Error(fillErr))
					return
				}

				if m, ok := pageMsgs[idx].Data.(dto.NoteSyncModifyMessage); ok {
					m.Content = content
					pageMsgs[idx].Data = m
				} else if mPtr, ok := pageMsgs[idx].Data.(*dto.NoteSyncModifyMessage); ok && mPtr != nil {
					copied := *mPtr
					copied.Content = content
					pageMsgs[idx].Data = copied
				}
			}()
		}
		wg.Wait()
	}

	toSend = make([]dto.WSQueuedMessage, 0, len(pageMsgs))
	for i, msg := range pageMsgs {
		if failed[i] {
			continue
		}
		// The body may have changed since the metadata query. Never pair two versions.
		if msg.NoteID != 0 {
			var m dto.NoteSyncModifyMessage
			var isModify bool
			if v, ok := msg.Data.(dto.NoteSyncModifyMessage); ok {
				m = v
				isModify = true
			} else if p, ok := msg.Data.(*dto.NoteSyncModifyMessage); ok && p != nil {
				m = *p
				isModify = true
			}
			if isModify && util.EncodeHash32(m.Content) != m.ContentHash {
				zap.L().Error("sendSyncPage: content changed or unreadable, dropping item",
					zap.Int64("uid", entry.UID),
					zap.String("vault", entry.Vault),
					zap.Int64("noteID", msg.NoteID),
					zap.String("path", m.Path),
					zap.String("contentHash", m.ContentHash))
				continue
			}
		}
		toSend = append(toSend, msg)
	}

	return toSend, isLast
}

// sendSyncPage 发送 entry.SentPage 指向的页（页元数据 + 该页全部明细），返回该页是否为最后一页。
// 不负责推进 SentPage、不负责判断是否标记完成 —— 这两件事由调用方 pump 统一处理，
// 使"发送"与"窗口推进"职责分离。调用前必须持有 entry.mu（由 pump 的调用者持有）。
func sendSyncPage(c *pkgapp.WebsocketClient, entry *syncDownloadEntry) (isLast bool) {
	page := entry.SentPage
	var ctx context.Context
	if c != nil && c.WsCtx != nil {
		ctx = c.Context()
	} else {
		ctx = context.Background()
	}

	toSend, isLast := prepareSyncPageMessages(ctx, entry, page)

	pageAction, ok := pageActionForType(entry.TypeName)
	if !ok {
		return isLast
	}
	if c == nil {
		return isLast
	}

	// An incomplete page must not authorize the client to commit the cursor.
	// Stop the pump and keep the previous checkpoint for the next round.
	if entry.TypeName == "note" && len(toSend) != min(entry.PageSize, len(entry.MessageQueue)-page*entry.PageSize) {
		if c != nil && c.ProtoVersion < 2 {
			syncDownloadCacheMap.CompareAndDelete(syncDownloadKey(entry.UID, entry.Context, entry.TypeName), entry)
		}
		entry.completedAt = time.Now()
		entry.MessageQueue = nil
		entry.FillContent = nil
		c.ToResponse(code.ErrorNoteSyncFailed.WithVault(entry.Vault).WithContext(entry.Context), NoteReceiveSync)
		return true
	}
	// 明细信封 pageIndex（§2.4）：仅 pv>=2 连接填写，旧连接维持零值/缺省
	withPageIndex := func(c2 *code.Code) *code.Code {
		if c.ProtoVersion >= 2 {
			return envelopePageIndex(c2, page)
		}
		return c2
	}

	// 1. 发送 Page 页面控制指示元数据 (TotalCount 为实际将发送的明细数，确保剔除异常项后客户端不会死等)
	c.ToResponse(withPageIndex(code.Success.WithData(dto.SyncPageMessage{
		PageIndex:  page,
		PageSize:   entry.PageSize,
		TotalCount: len(toSend),
		IsLast:     isLast,
	})).WithVault(entry.Vault).WithContext(entry.Context), string(pageAction))

	// 2. 紧接着逐个发送本页的所有有效明细消息
	for _, msg := range toSend {
		c.ToResponse(withPageIndex(code.Success.WithData(msg.Data)).WithVault(entry.Vault).WithContext(msg.Context), msg.Action)
	}

	return isLast
}

// handlePageAck 实现四处 XxxSyncPageAck handler 共用的 §4.2 分支表。
// 调用前 entry 必须已通过 syncDownloadGet 找到；本函数内部获取并释放 entry.mu。
func handlePageAck(c *pkgapp.WebsocketClient, entry *syncDownloadEntry, pageIndex int, typeName string, log *zap.Logger, traceID string) {
	entry.mu.Lock()
	defer entry.mu.Unlock()

	if !entry.completedAt.IsZero() {
		// Entry already sent its isLast page and is retained in tombstone state;
		// respond idempotently with an empty terminal page so late/duplicate ACKs terminate cleanly.
		log.Debug("SyncPageAck: entry already completed (tombstone), replying with terminal page",
			zap.String(logger.FieldTraceID, traceID),
			zap.String("type", typeName),
			zap.String("context", entry.Context),
			zap.Int("got", pageIndex))
		nextPage := pageIndex + 1
		if nextPage < 0 {
			nextPage = 0
		}
		sendTerminalSyncPageFunc(c, entry.TypeName, entry.Vault, entry.Context, nextPage, entry.PageSize)
		return
	}

	if pageIndex == -1 {
		// 首拉或首拉重传：同时重置 AckedPage=0 和 SentPage=0 再 pump()，彻底修复首拉重传死锁 (#498)
		// First pull or first-pull retransmit: reset BOTH AckedPage=0 and SentPage=0 before pump()
		entry.AckedPage = 0
		entry.SentPage = 0
		entry.UpdatedAt = time.Now()
		pump(c, entry)
		return
	}

	switch {
	case pageIndex < entry.AckedPage-1:
		// 过期重复 ack：忽略
		log.Debug("SyncPageAck: expired duplicate ack, ignoring",
			zap.String(logger.FieldTraceID, traceID),
			zap.String("type", typeName),
			zap.String("context", entry.Context),
			zap.Int("ackedPage", entry.AckedPage),
			zap.Int("got", pageIndex))
	case pageIndex == entry.AckedPage-1:
		// 客户端重发了上一 ack，说明它没收到后续页：回退 SentPage=AckedPage，重发窗口
		log.Warn("SyncPageAck: received retransmitted ack for previous page, rewinding window and resending",
			zap.String(logger.FieldTraceID, traceID),
			zap.String("type", typeName),
			zap.String("context", entry.Context),
			zap.Int("ackedPage", entry.AckedPage),
			zap.Int("sentPage", entry.SentPage),
			zap.Int("got", pageIndex))
		entry.SentPage = entry.AckedPage
		entry.UpdatedAt = time.Now()
		pump(c, entry)
	case pageIndex < entry.SentPage:
		// AckedPage-1 < pageIndex < SentPage：正常推进水位（允许乱序 ack，取最高水位）
		entry.AckedPage = pageIndex + 1
		entry.UpdatedAt = time.Now()
		pump(c, entry)
	default:
		// pageIndex >= SentPage：客户端 ack 了一个从未发过的页，异常，仅告警不处理
		log.Warn("SyncPageAck: client acked a page never sent, ignoring",
			zap.String(logger.FieldTraceID, traceID),
			zap.String("type", typeName),
			zap.String("context", entry.Context),
			zap.Int("sentPage", entry.SentPage),
			zap.Int("got", pageIndex))
	}
}
