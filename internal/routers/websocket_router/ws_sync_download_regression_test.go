package websocket_router

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/haierkeys/fast-note-sync-service/internal/app"
	"github.com/haierkeys/fast-note-sync-service/internal/domain"
	"github.com/haierkeys/fast-note-sync-service/internal/dto"
	"github.com/haierkeys/fast-note-sync-service/internal/service/mocks"
	pkgapp "github.com/haierkeys/fast-note-sync-service/pkg/app"
	"github.com/haierkeys/fast-note-sync-service/pkg/util"
	"github.com/haierkeys/fast-note-sync-service/pkg/workerpool"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

// TestDownloadSync_FirstPullRetransmit_NoDeadlock verifies #498:
// When page 0 is sent on initial pageIndex=-1 and lost, a retransmitted pageIndex=-1 MUST reset
// BOTH AckedPage=0 and SentPage=0 and re-send page 0 (both Window=0 and Window=4).
func TestDownloadSync_FirstPullRetransmit_NoDeadlock(t *testing.T) {
	for _, window := range []int{0, 4} {
		t.Run(fmt.Sprintf("window=%d", window), func(t *testing.T) {
			var sentLog []int
			withFakeSendSyncPage(t, &sentLog)

			ctx := fmt.Sprintf("ctx-retransmit-w%d", window)
			entry := newTestDownloadEntry(ctx, 5, window)
			syncDownloadStore(77, ctx, "note", entry)
			t.Cleanup(func() { syncDownloadDelete(77, ctx, "note") })

			// First pull (-1)
			handlePageAck(nil, entry, -1, "note", zap.NewNop(), "trace-1")
			firstCount := len(sentLog)
			require.Greater(t, firstCount, 0)
			require.Equal(t, 0, sentLog[0])

			// Simulate page 0 lost -> client retransmits pageIndex = -1 after 15s
			handlePageAck(nil, entry, -1, "note", zap.NewNop(), "trace-1")
			require.Equal(t, firstCount*2, len(sentLog), "retransmitted pageIndex=-1 MUST re-send initial window instead of deadlocking")
			require.Equal(t, 0, sentLog[firstCount], "retransmitted window MUST restart from page 0")
		})
	}
}

// TestDownloadSync_StoreBeforeEnd_And_MissingEntryTerminalPage verifies #498:
// 1. doNoteSync stores the download cache entry BEFORE sending NoteSyncEnd (zero TOCTOU window).
// 2. When a *SyncPageAck arrives for a missing entry, the server replies with an empty
//    SyncPageMessage{IsLast: true, TotalCount: 0} carrying vault & context to break the 15s retry loop.
// 3. When a late duplicate ACK arrives on a completed tombstone entry, the server replies idempotently
//    with IsLast: true, TotalCount: 0.
func TestDownloadSync_StoreBeforeEnd_And_MissingEntryTerminalPage(t *testing.T) {
	mockNoteSvc := new(mocks.MockNoteService)
	mockVaultSvc := new(mocks.MockVaultService)
	mockNoteSvc.On("WithClient", mock.Anything, mock.Anything, mock.Anything).Return(mockNoteSvc)
	mockVaultSvc.On("GetOrCreate", mock.Anything, int64(201), "v1").Return(&domain.Vault{ID: 1}, nil)

	mockNoteSvc.On("ListByLastTime", mock.Anything, int64(201), mock.Anything).Return([]*dto.NoteDTO{
		{
			ID:               10,
			Path:             "a.md",
			PathHash:         util.EncodeHash32("a.md"),
			ContentHash:      util.EncodeHash32("hello"),
			Mtime:            1000,
			Ctime:            1000,
			UpdatedTimestamp: 1000,
		},
	}, nil)
	mockNoteSvc.On("GetByID", mock.Anything, int64(201), int64(10)).Return(&dto.NoteDTO{
		ID:      10,
		Content: "hello",
	}, nil)

	testApp := newTestAppWithServices(&app.Services{
		NoteService:  mockNoteSvc,
		VaultService: mockVaultSvc,
	})
	handler := NewNoteWSHandler(testApp)

	h := newTestWSHarness(t, 201, "p:ws c:* f:note_rw", "", false, 2)
	c := h.ServerConn

	syncCtx := "ctx-store-before-end"
	t.Cleanup(func() { syncDownloadDelete(201, syncCtx, "note") })

	// Run doNoteSync; the very instant NoteSyncEnd arrives on the client socket, the cache entry MUST already exist!
	handler.doNoteSync(c, &dto.NoteSyncRequest{
		Context: syncCtx,
		Vault:   "v1",
	})

	endFrame := h.Capture.nextFrame(t, 2*time.Second)
	require.Equal(t, string(NoteSyncEnd), endFrame.Action)

	entry, ok := syncDownloadGet(201, syncCtx, "note")
	require.True(t, ok, "download cache entry MUST be stored before NoteSyncEnd is sent")
	require.NotNil(t, entry.ConnDone, "entry MUST bind connection ConnDone channel")

	// Pull page 0 (which is also isLast)
	ackPayload, _ := json.Marshal(dto.SyncPageAckRequest{Context: syncCtx, Vault: "v1", PageIndex: -1})
	handler.NoteSyncPageAck(c, &pkgapp.WebSocketMessage{Type: NoteSyncPageAck, Data: ackPayload})

	pageFrame := h.Capture.nextFrame(t, 2*time.Second)
	require.Equal(t, string(NoteSyncPage), pageFrame.Action)
	detailFrame := h.Capture.nextFrame(t, 2*time.Second)
	require.Equal(t, string(NoteSyncModify), detailFrame.Action)

	// Entry should now be in completed tombstone state; late duplicate ACK gets idempotent terminal IsLast:true page
	require.True(t, entry.isCompleted())
	handler.NoteSyncPageAck(c, &pkgapp.WebSocketMessage{Type: NoteSyncPageAck, Data: ackPayload})
	lateFrame := h.Capture.nextFrame(t, 2*time.Second)
	require.Equal(t, string(NoteSyncPage), lateFrame.Action)
	require.Equal(t, "v1", lateFrame.Res.Vault)
	require.Equal(t, syncCtx, lateFrame.Res.Context)
	dataMap, ok := lateFrame.Res.Data.(map[string]any)
	require.True(t, ok)
	require.Equal(t, true, dataMap["isLast"])
	require.Equal(t, float64(0), dataMap["totalCount"])

	// Truly missing entry -> NoteSyncPageAck MUST NOT silently drop; MUST send empty IsLast:true terminal page
	missingAck, _ := json.Marshal(dto.SyncPageAckRequest{Context: "ctx-does-not-exist", Vault: "v1", PageIndex: 2})
	handler.NoteSyncPageAck(c, &pkgapp.WebSocketMessage{Type: NoteSyncPageAck, Data: missingAck})
	termFrame := h.Capture.nextFrame(t, 2*time.Second)
	require.Equal(t, string(NoteSyncPage), termFrame.Action)
	require.Equal(t, "v1", termFrame.Res.Vault)
	require.Equal(t, "ctx-does-not-exist", termFrame.Res.Context)
	termData, ok := termFrame.Res.Data.(map[string]any)
	require.True(t, ok)
	require.Equal(t, true, termData["isLast"])
	require.Equal(t, float64(0), termData["totalCount"])
}

// TestDownloadSync_ConnLifecycle_TTL_UIDIsolation_RaceFree verifies:
// 1. Live ConnDone prevents 10-minute TTL eviction (large vault slow page processing).
// 2. Closing ConnDone allows cleanupExpiredDownloadEntries to reclaim the entry.
// 3. Completed tombstone is retained for <60s and reclaimed after >60s.
// 4. UID isolation prevents same-context collision across users.
// 5. Concurrent handlePageAck + cleanupExpiredDownloadEntries has zero data races.
func TestDownloadSync_ConnLifecycle_TTL_UIDIsolation_RaceFree(t *testing.T) {
	connDone := make(chan struct{})
	ctx := "shared-ctx"

	e1 := newTestDownloadEntry(ctx, 5, 2)
	e1.ConnDone = connDone
	syncDownloadStore(1001, ctx, "note", e1)
	t.Cleanup(func() { syncDownloadDelete(1001, ctx, "note") })

	e2 := newTestDownloadEntry(ctx, 3, 2)
	syncDownloadStore(1002, ctx, "note", e2)
	t.Cleanup(func() { syncDownloadDelete(1002, ctx, "note") })

	// UID isolation: UID 1001 and UID 1002 with identical context are completely separate entries
	got1, ok1 := syncDownloadGet(1001, ctx, "note")
	got2, ok2 := syncDownloadGet(1002, ctx, "note")
	require.True(t, ok1 && ok2)
	require.NotSame(t, got1, got2)

	// Age both entries past 10m TTL (30 minutes ago)
	future := time.Now().Add(30 * time.Minute)
	cleanupExpiredDownloadEntries(future)

	// e1 has live ConnDone -> MUST survive even after 30 minutes!
	_, alive1 := syncDownloadGet(1001, ctx, "note")
	require.True(t, alive1, "active entry with live ConnDone MUST NOT be evicted by 10m TTL")

	// e2 has nil ConnDone -> evicted after 10m TTL
	_, alive2 := syncDownloadGet(1002, ctx, "note")
	require.False(t, alive2, "unbound entry past 10m TTL should be evicted")

	// Close ConnDone -> e1 is now reclaimed on next cleanup sweep
	close(connDone)
	cleanupExpiredDownloadEntries(time.Now())
	_, alive1AfterClose := syncDownloadGet(1001, ctx, "note")
	require.False(t, alive1AfterClose, "entry with closed ConnDone MUST be cleaned up")

	// Completed tombstone retention (60s)
	eTomb := newTestDownloadEntry("ctx-tomb", 1, 0)
	eTomb.completedAt = time.Now()
	syncDownloadStore(1003, "ctx-tomb", "note", eTomb)
	t.Cleanup(func() { syncDownloadDelete(1003, "ctx-tomb", "note") })

	cleanupExpiredDownloadEntries(time.Now().Add(30 * time.Second))
	_, stillThere := syncDownloadGet(1003, "ctx-tomb", "note")
	require.True(t, stillThere, "tombstone must be retained within 60s")

	cleanupExpiredDownloadEntries(time.Now().Add(90 * time.Second))
	_, gone := syncDownloadGet(1003, "ctx-tomb", "note")
	require.False(t, gone, "tombstone must be evicted after 60s")

	// Race stress: concurrent handlePageAck + cleanupExpiredDownloadEntries
	var sentMu sync.Mutex
	var sentLog []int
	orig := sendSyncPageFunc
	sendSyncPageFunc = func(c *pkgapp.WebsocketClient, entry *syncDownloadEntry) bool {
		sentMu.Lock()
		sentLog = append(sentLog, entry.SentPage)
		sentMu.Unlock()
		return entry.SentPage == entry.totalPages()-1
	}
	t.Cleanup(func() { sendSyncPageFunc = orig })

	eRace := newTestDownloadEntry("ctx-race", 20, 4)
	raceDone := make(chan struct{})
	eRace.ConnDone = raceDone
	syncDownloadStore(1004, "ctx-race", "note", eRace)
	t.Cleanup(func() { syncDownloadDelete(1004, "ctx-race", "note") })

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		handlePageAck(nil, eRace, -1, "note", zap.NewNop(), "race")
		for p := 0; p < 20; p++ {
			handlePageAck(nil, eRace, p, "note", zap.NewNop(), "race")
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 50; i++ {
			cleanupExpiredDownloadEntries(time.Now())
		}
	}()
	wg.Wait()
	close(raceDone)
}

// TestSendSyncPage_FillContentFailure_NeverSendsEmptyContent verifies P0 #522:
// 1. If FillContent returns an error, the note is excluded (never sent with Content: "").
// 2. If FillContent returns "" while ContentHash != EncodeHash32(""), the invariant guard drops it.
// 3. A genuinely empty note (Content == "" && ContentHash == EncodeHash32("")) IS allowed.
// 4. When noteContentFillPool is closed/full, prepareSyncPageMessages falls back synchronously.
func TestSendSyncPage_FillContentFailure_NeverSendsEmptyContent(t *testing.T) {
	emptyHash := util.EncodeHash32("")
	goodHash := util.EncodeHash32("real body")

	entry := &syncDownloadEntry{
		UID:      301,
		Context:  "ctx-fill",
		TypeName: "note",
		Vault:    "v1",
		PageSize: 10,
		MessageQueue: []dto.WSQueuedMessage{
			{
				Action: NoteSyncModify,
				NoteID: 1,
				Data:   dto.NoteSyncModifyMessage{Path: "good.md", ContentHash: goodHash},
			},
			{
				Action: NoteSyncModify,
				NoteID: 2,
				Data:   dto.NoteSyncModifyMessage{Path: "ghost_err.md", ContentHash: goodHash},
			},
			{
				Action: NoteSyncModify,
				NoteID: 3,
				Data:   dto.NoteSyncModifyMessage{Path: "corrupt_empty.md", ContentHash: goodHash},
			},
			{
				Action: NoteSyncModify,
				NoteID: 4,
				Data:   dto.NoteSyncModifyMessage{Path: "legit_empty.md", ContentHash: emptyHash},
			},
		},
		FillContent: func(ctx context.Context, noteID int64) (string, error) {
			switch noteID {
			case 1:
				return "real body", nil
			case 2:
				return "", errors.New("disk read failed: file missing")
			case 3:
				return "", nil // Corrupt empty content despite non-empty ContentHash
			case 4:
				return "", nil // Legitimately empty note
			default:
				return "", errors.New("unexpected")
			}
		},
	}

	toSend, isLast := prepareSyncPageMessages(context.Background(), entry, 0)
	require.True(t, isLast)
	require.Len(t, toSend, 2, "failed and invariant-violating notes MUST be excluded")

	paths := make(map[string]string)
	for _, m := range toSend {
		nm, ok := m.Data.(dto.NoteSyncModifyMessage)
		require.True(t, ok)
		paths[nm.Path] = nm.Content
	}
	require.Equal(t, "real body", paths["good.md"])
	_, hasLegitEmpty := paths["legit_empty.md"]
	require.True(t, hasLegitEmpty)
	_, hasGhostErr := paths["ghost_err.md"]
	require.False(t, hasGhostErr, "ghost record with FillContent error MUST NOT be sent with empty content")
	_, hasCorruptEmpty := paths["corrupt_empty.md"]
	require.False(t, hasCorruptEmpty, "empty content with non-empty ContentHash MUST be dropped by invariant guard")

	// Also verify synchronous fallback when noteContentFillPool is closed (simulating pool rejection)
	origPool := noteContentFillPool
	closedPool := workerpool.New(&workerpool.Config{MaxWorkers: 1, QueueSize: 1}, nil)
	_ = closedPool.Shutdown(context.Background())
	noteContentFillPool = closedPool
	t.Cleanup(func() { noteContentFillPool = origPool })

	fallbackSend, _ := prepareSyncPageMessages(context.Background(), entry, 0)
	require.Len(t, fallbackSend, 2, "pool rejection MUST fall back to synchronous FillContent instead of dropping valid notes")
}

// TestSyncBatch_AtomicCollect_And_UIDIsolation_RaceFree verifies:
// 1. Concurrent collectBatch calls (including duplicate final batch retransmits) trigger ready==true AT MOST ONCE.
// 2. Concurrent cleanupExpiredBatchEntries does not race with collectBatch.
// 3. Same context across different UIDs is strictly isolated.
func TestSyncBatch_AtomicCollect_And_UIDIsolation_RaceFree(t *testing.T) {
	ctx := "ctx-batch-race"
	t.Cleanup(func() {
		syncBatchDelete(501, ctx, "note")
		syncBatchDelete(502, ctx, "note")
	})

	// UID isolation
	eA, createdA := syncBatchGetOrCreate(501, ctx, "note", 2)
	eB, createdB := syncBatchGetOrCreate(502, ctx, "note", 2)
	require.True(t, createdA && createdB)
	require.NotSame(t, eA, eB)

	// Concurrent finalization stress with duplicate retransmits
	const totalBatches = 5
	eRace, _ := syncBatchGetOrCreate(503, "ctx-atomic", "note", totalBatches)
	t.Cleanup(func() { syncBatchDelete(503, "ctx-atomic", "note") })

	var readyCount atomic.Int32
	var collectedItems []interface{}
	var collectMu sync.Mutex

	var wg sync.WaitGroup
	// Each batchIndex sent 4 times concurrently to simulate aggressive parallel retransmits
	for b := 0; b < totalBatches; b++ {
		for rep := 0; rep < 4; rep++ {
			batchIdx := b
			wg.Add(1)
			go func() {
				defer wg.Done()
				ready, items, _, _ := eRace.collectBatch(503, "ctx-atomic", "note", batchIdx, []interface{}{fmt.Sprintf("item-%d", batchIdx)}, nil, nil)
				if ready {
					readyCount.Add(1)
					collectMu.Lock()
					collectedItems = items
					collectMu.Unlock()
				}
			}()
		}
	}
	// Run cleanup concurrently to prove zero DATA RACE on UpdatedAt
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 30; i++ {
			cleanupExpiredBatchEntries(time.Now())
		}
	}()
	wg.Wait()

	require.Equal(t, int32(1), readyCount.Load(), "exactly ONE goroutine must win completion and trigger do*Sync")
	require.Len(t, collectedItems, totalBatches)
}
