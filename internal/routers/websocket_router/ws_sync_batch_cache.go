package websocket_router

import (
	"fmt"
	"sync"
	"time"

	pkgapp "github.com/haierkeys/fast-note-sync-service/pkg/app"
	"github.com/haierkeys/fast-note-sync-service/pkg/code"
)

const (
	syncPull = "pull"
	syncPush = "push"
)

type syncBatchScope struct {
	vault, direction string
	lastTime         int64
}

// A batch arriving out of order must not turn a pull into a write.
func beginSyncBatch(c *pkgapp.WebsocketClient, msgCtx, kind string, scope syncBatchScope, index, total int) (*syncBatchEntry, bool, bool) {
	reject := func(reason *code.Code) (*syncBatchEntry, bool, bool) {
		c.ToResponse(reason.WithVault(scope.vault).WithContext(msgCtx))
		return nil, false, false
	}
	switch scope.direction {
	case "", syncPull:
	case syncPush:
		permission := "note_w"
		if kind == "file" {
			permission = "file_w"
		}
		if !pkgapp.VerifyPermissions(c.GetScope(), "ws", c.ClientType(), permission) {
			return reject(code.ErrorAuthTokenScopeRestricted)
		}
	default:
		return reject(code.ErrorInvalidParams.WithDetails("Invalid sync direction"))
	}
	if total <= 1 {
		return nil, false, true
	}
	if index < 0 || index >= total {
		return reject(code.ErrorInvalidParams.WithDetails("Invalid sync batch index"))
	}
	entry, created := scopedSyncBatch(c.User.UID, msgCtx, kind, total, scope)
	if entry.scope != scope || entry.TotalBatches != total {
		return reject(code.ErrorInvalidParams.WithDetails("Inconsistent sync batch parameters"))
	}
	return entry, created, true
}

// syncBatchEntry 单个类型的分批缓存条目
// key 格式："{uid}_{context}_{type}"，例如 "1_uuid-xxx_note"、"1_uuid-xxx_file"
// 这样不同用户之间、以及 NoteSync / FileSync / SettingSync / FolderSync 即使共用同一 context 也不会互相污染
// Single-type batch cache entry. Key format: "{uid}_{context}_{type}" for UID and cross-type isolation.
type syncBatchEntry struct {
	scope           syncBatchScope   // Fixed at LoadOrStore, including when batches arrive out of order.
	mu              sync.Mutex       // 保护并发 append 与完成态切换（Guards concurrent appends & completion state）
	Items           []interface{}    // 累积的分批数据（Accumulated batch items）
	ReceivedCount   int              // 已收到批次数（Received batch count）
	TotalBatches    int              // 期望总批次数（Expected total batches）
	ReceivedIndexes map[int]struct{} // 已收到的 BatchIndex 集合，用于去重重复上传（Received BatchIndex set, dedups retransmitted batches）
	completed       bool             // 标记是否已集齐并移交 do*Sync，防止并发重复触发

	DelItems     []interface{} // 删除列表（Delete list）
	MissingItems []interface{} // 缺失列表（Missing list）

	UpdatedAt time.Time // 最近一次更新时间，用于 TTL 清理（Last update time for TTL cleanup; guarded by mu）
}

// markBatchReceived 检查给定 BatchIndex 是否已经收到过；若是首次收到则记录并返回 false，
// 若是重复收到（客户端因未收到 ack 而重传）则返回 true，调用方应跳过 append/计数、只重发 ack。
// 调用前必须持有 entry.mu。
// markBatchReceived checks whether batchIndex has already been received; on first receipt
// it records it and returns false, on a duplicate (client retransmitted after missing the
// ack) it returns true and the caller should skip append/count and just resend the ack.
// Caller must hold entry.mu.
func (e *syncBatchEntry) markBatchReceived(batchIndex int) (isDuplicate bool) {
	if e.ReceivedIndexes == nil {
		e.ReceivedIndexes = make(map[int]struct{})
	}
	if _, ok := e.ReceivedIndexes[batchIndex]; ok {
		return true
	}
	e.ReceivedIndexes[batchIndex] = struct{}{}
	return false
}

// collectBatch atomically deduplicates batchIndex, appends batch items, checks whether all
// batches have arrived, marks completed=true, deletes the entry from syncBatchCacheMap, and
// returns copied slices ONLY to the single goroutine that completes collection.
// This eliminates duplicate do*Sync invocations and slice read/write data races under ParallelEnabled.
func (e *syncBatchEntry) collectBatch(
	uid int64, ctxKey, typeName string, batchIndex int,
	items, delItems, missingItems []interface{},
) (ready bool, allItems, allDelItems, allMissingItems []interface{}) {
	e.mu.Lock()
	defer e.mu.Unlock()

	if e.completed {
		return false, nil, nil, nil
	}

	if !e.markBatchReceived(batchIndex) {
		e.Items = append(e.Items, items...)
		e.DelItems = append(e.DelItems, delItems...)
		e.MissingItems = append(e.MissingItems, missingItems...)
		e.ReceivedCount++
		e.UpdatedAt = time.Now()
	}

	if e.ReceivedCount < e.TotalBatches {
		return false, nil, nil, nil
	}

	e.completed = true
	syncBatchDelete(uid, ctxKey, typeName)

	allItems = make([]interface{}, len(e.Items))
	copy(allItems, e.Items)
	allDelItems = make([]interface{}, len(e.DelItems))
	copy(allDelItems, e.DelItems)
	allMissingItems = make([]interface{}, len(e.MissingItems))
	copy(allMissingItems, e.MissingItems)
	return true, allItems, allDelItems, allMissingItems
}

// syncBatchCacheMap 全局分批缓存 Map（Global batch cache map）
var syncBatchCacheMap sync.Map

const syncBatchCacheTTL = 5 * time.Minute

func init() {
	// 后台协程定时清理过期缓存，防止客户端异常离线导致内存泄漏
	// Background goroutine periodically cleans expired entries to prevent memory leaks on client disconnect
	go func() {
		for {
			time.Sleep(1 * time.Minute)
			cleanupExpiredBatchEntries(time.Now())
		}
	}()
}

// cleanupExpiredBatchEntries sweeps syncBatchCacheMap safely under each entry's mutex.
func cleanupExpiredBatchEntries(now time.Time) {
	syncBatchCacheMap.Range(func(k, v interface{}) bool {
		entry := v.(*syncBatchEntry)
		entry.mu.Lock()
		expired := now.Sub(entry.UpdatedAt) > syncBatchCacheTTL
		entry.mu.Unlock()
		if expired {
			syncBatchCacheMap.Delete(k)
		}
		return true
	})
}

// syncBatchKey 构造缓存 key（Build cache key from uid + context + type name）
func syncBatchKey(uid int64, context, typeName string) string {
	return fmt.Sprintf("%d_%s_%s", uid, context, typeName)
}

// syncBatchGetOrCreate 获取或创建指定 uid+context+type 的缓存条目，created 表示本次调用是否新建了条目。
func syncBatchGetOrCreate(uid int64, context, typeName string, totalBatches int) (entry *syncBatchEntry, created bool) {
	return scopedSyncBatch(uid, context, typeName, totalBatches, syncBatchScope{})
}

func scopedSyncBatch(uid int64, context, typeName string, totalBatches int, scope syncBatchScope) (entry *syncBatchEntry, created bool) {
	key := syncBatchKey(uid, context, typeName)
	val, loaded := syncBatchCacheMap.LoadOrStore(key, &syncBatchEntry{
		scope:           scope,
		Items:           make([]interface{}, 0),
		DelItems:        make([]interface{}, 0),
		MissingItems:    make([]interface{}, 0),
		TotalBatches:    totalBatches,
		ReceivedIndexes: make(map[int]struct{}),
		UpdatedAt:       time.Now(),
	})
	return val.(*syncBatchEntry), !loaded
}

// syncBatchDelete 清理指定 uid+context+type 的缓存条目
// Delete the batch cache entry for the given uid + context + type
func syncBatchDelete(uid int64, context, typeName string) {
	syncBatchCacheMap.Delete(syncBatchKey(uid, context, typeName))
}
