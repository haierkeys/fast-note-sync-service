package app

import (
	"crypto/sha256"
	"errors"
	"os"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
)

type pendingSyncChange struct {
	failDelete bool
	done       bool
}

func (p *pendingSyncChange) RecoverSyncOutbox(f func(int64, string) error) error {
	return f(3, "vault")
}
func (p *pendingSyncChange) DrainSyncOutbox(uid int64, vault string, publish func(string, string, int64) error) error {
	if p.done {
		return nil
	}
	if err := publish("note", "op1", 1234); err != nil {
		return err
	}
	if p.failDelete {
		return errors.New("delete interrupted")
	}
	p.done = true
	return nil
}

func TestSyncOutboxCrashAfterPublish(t *testing.T) {
	dir := t.TempDir()
	j, err := newSyncJournal(dir)
	require.NoError(t, err)
	pending := &pendingSyncChange{failDelete: true}
	w := &WebsocketServer{journal: j, outbox: pending}
	require.ErrorContains(t, w.flushSyncJournal("3", "vault"), "delete interrupted")
	pending.failDelete = false
	j, err = newSyncJournal(dir)
	require.NoError(t, err)
	w = &WebsocketServer{journal: j}
	w.SetSyncOutbox(pending)
	require.True(t, pending.done)
	head, err := j.replay("3", "vault", j.epoch, 0)
	require.NoError(t, err)
	require.EqualValues(t, 1, head.Seq)
	require.Equal(t, []syncRevision{{Seq: 1, Stamp: 1234, Kind: "note"}}, head.Changes)
}

func TestSyncOutboxJournalUnavailable(t *testing.T) {
	j, err := newSyncJournal(t.TempDir())
	require.NoError(t, err)
	pending := new(pendingSyncChange)
	w := &WebsocketServer{journal: j, outbox: pending}
	hist := j.histPath(sha256.Sum256([]byte("3\x00vault")))
	require.NoError(t, os.Mkdir(hist, 0700))
	require.Error(t, w.flushSyncJournal("3", "vault"))
	require.False(t, pending.done)
	require.NoError(t, os.Remove(hist))
	var g sync.WaitGroup
	for i := 0; i < 8; i++ {
		g.Add(1)
		go func() {
			defer g.Done()
			if err := w.flushSyncJournal("3", "vault"); err != nil {
				t.Error(err)
			}
		}()
	}
	g.Wait()
	head, err := j.head("3", "vault", false)
	require.NoError(t, err)
	require.EqualValues(t, 1, head.Seq)
}
