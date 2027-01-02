package app

import (
	"crypto/sha256"
	"fmt"
	"maps"
	"os"
	"runtime"
	"strconv"

	"go.uber.org/zap"
)

// SyncOutbox bridges tenant persistence and the existing bounded metadata journal.
// The publisher never replays stale bodies or directly advances a client cursor.
type SyncOutbox interface {
	RecoverSyncOutbox(flush func(uid int64, vault string) error) error
	DrainSyncOutbox(uid int64, vault string, publish func(kind, key string, stamp int64) error) error
}

// SetSyncOutbox runs once during server wiring, before accepting connections.
func (w *WebsocketServer) SetSyncOutbox(outbox SyncOutbox) {
	w.outbox = outbox
	if w.journal == nil || outbox == nil {
		return
	}
	err := outbox.RecoverSyncOutbox(func(uid int64, vault string) error {
		return w.flushSyncJournal(strconv.FormatInt(uid, 10), vault)
	})
	if err != nil {
		log(LogWarn, "Pending sync changes retained for retry", zap.Error(err))
	}
}

func (c *WebsocketClient) FlushSyncJournal(vault string) {
	if c.Server == nil {
		return
	}
	if err := c.Server.flushSyncJournal(c.UserID(), vault); err != nil {
		log(LogWarn, "Pending sync changes retained for retry", zap.Error(err))
	}
}

func (w *WebsocketServer) flushSyncJournal(uid, vault string) error {
	j := w.journal
	if w.outbox == nil || j == nil {
		return nil
	}
	id, err := strconv.ParseInt(uid, 10, 64)
	if err != nil {
		return err
	}
	key := sha256.Sum256([]byte(uid + "\x00" + vault))
	st := j.vaultState(key)
	st.mu.Lock()
	defer st.mu.Unlock()
	if err := j.loadLocked(key, st); err != nil {
		return err
	}
	return w.outbox.DrainSyncOutbox(id, vault, func(kind, operation string, stamp int64) error {
		if operation == "" || kind == "" {
			return fmt.Errorf("invalid sync outbox entry")
		}
		// A crash can leave the event in SQL after publishing the snapshot.
		// Per-kind checkpoints survive both history rollover and unrelated writes.
		if st.delivered[kind] == operation {
			return nil
		}
		delivered := maps.Clone(st.delivered)
		if delivered == nil {
			delivered = make(map[string]string)
		}
		delivered[kind] = operation
		return j.appendLocked(key, st, syncRevision{Kind: kind, Stamp: stamp}, delivered)
	})
}

func syncJournalDir(dir string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}
