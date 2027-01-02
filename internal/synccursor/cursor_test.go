package synccursor

import (
	"sync"
	"testing"
	"time"
)

func TestSyncCursor_BeforeReadHoldsBehindInFlightWrite(t *testing.T) {
	const uid int64 = 9001
	const otherUID int64 = 9002

	beforeStart := time.Now().UnixMilli()
	done := BeginWrite(uid)
	afterStart := time.Now().UnixMilli()

	// Wait so wall clock advances strictly past the in-flight write's start millisecond.
	time.Sleep(15 * time.Millisecond)

	cursorWhileActive := BeforeRead(uid)
	if cursorWhileActive >= beforeStart {
		t.Fatalf("expected BeforeRead(uid=%d) < %d while write is active, got %d", uid, beforeStart, cursorWhileActive)
	}
	if cursorWhileActive >= afterStart {
		t.Fatalf("expected BeforeRead(uid=%d) < %d while write is active, got %d", uid, afterStart, cursorWhileActive)
	}

	// Another UID without active writers must not be held back.
	otherCursor := BeforeRead(otherUID)
	if otherCursor <= afterStart {
		t.Fatalf("expected BeforeRead(otherUID=%d) > %d, got %d", otherUID, afterStart, otherCursor)
	}

	// Calling done() twice must be idempotent and never corrupt counts.
	done()
	done()

	time.Sleep(5 * time.Millisecond)
	cursorAfterDone := BeforeRead(uid)
	if cursorAfterDone <= afterStart {
		t.Fatalf("expected BeforeRead(uid=%d) > %d after write completes, got %d", uid, afterStart, cursorAfterDone)
	}

	mu.Lock()
	_, stillTracked := active[uid]
	mu.Unlock()
	if stillTracked {
		t.Fatalf("expected active[%d] to be cleaned up after done()", uid)
	}
}

func TestSyncCursor_ConcurrentRace(t *testing.T) {
	const workers = 16
	const iters = 50
	var wg sync.WaitGroup

	for w := 0; w < workers; w++ {
		uid := int64(9100 + (w % 4))
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < iters; i++ {
				func() {
					done := BeginWrite(uid)
					defer done()
					_ = BeforeRead(uid)
					time.Sleep(time.Millisecond)
				}()
				_ = BeforeRead(uid)
			}
		}()
	}
	wg.Wait()

	mu.Lock()
	defer mu.Unlock()
	for uid := int64(9100); uid < 9104; uid++ {
		if len(active[uid]) != 0 {
			t.Fatalf("leaked active writers for uid=%d: %v", uid, active[uid])
		}
	}
}
