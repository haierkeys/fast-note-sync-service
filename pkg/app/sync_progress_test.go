package app

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestScopedProgressAndRestart(t *testing.T) {
	if j, err := newSyncJournal(""); err != nil || j != nil {
		t.Fatal("journal must be opt-in")
	}
	dir := t.TempDir()
	j, err := newSyncJournal(dir)
	if err != nil {
		t.Fatal(err)
	}
	var writers sync.WaitGroup
	for i := 0; i < 300; i++ {
		writers.Add(1)
		go func() {
			defer writers.Done()
			if _, err := j.head("1", "private vault", true); err != nil {
				t.Error(err)
			}
		}()
	}
	writers.Wait()
	h, err := j.head("1", "private vault", false)
	if err != nil || h.Seq != 300 {
		t.Fatal(h, err)
	}
	for _, scope := range [][2]string{{"2", "private vault"}, {"1", "other"}} {
		if other, err := j.head(scope[0], scope[1], false); err != nil || other.Seq != 0 {
			t.Fatal(other, err)
		}
		if other, err := j.replay(scope[0], scope[1], j.epoch, 0); err != nil || other.Seq != 0 || other.Inventory {
			t.Fatal(other, err)
		}
	}
	j.mu.Lock()
	inMemVaults := len(j.vaults)
	j.mu.Unlock()
	if inMemVaults != 1 {
		t.Fatalf("reads on untouched vaults should not grow syncJournal.vaults; got %d entries", inMemVaults)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var seqFiles []string
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".seq") {
			seqFiles = append(seqFiles, e.Name())
		}
	}
	if len(seqFiles) != 1 {
		t.Fatalf("reads should not allocate per-vault storage; got seq files: %v", seqFiles)
	}
	j2, err := newSyncJournal(dir)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := j2.head("1", "private vault", false)
	if err != nil || restored.Seq != h.Seq || restored.Epoch != h.Epoch {
		t.Fatalf("expected restored seq=%d epoch=%s, got %+v err=%v", h.Seq, h.Epoch, restored, err)
	}
	next, err := j2.head("1", "private vault", true)
	if err != nil || next.Epoch != h.Epoch || next.Seq != h.Seq+1 {
		t.Fatalf("expected next seq=%d epoch=%s, got %+v err=%v", h.Seq+1, h.Epoch, next, err)
	}
	if err := os.WriteFile(filepath.Join(dir, seqFiles[0]), []byte("bad"), 0600); err != nil {
		t.Fatal(err)
	}
	j3, err := newSyncJournal(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := j3.head("1", "private vault", true); err == nil {
		t.Fatal("corrupt reservation accepted")
	}
}

func TestSyncJournalRestartReplayAndCorruption(t *testing.T) {
	dir := t.TempDir()
	j, err := newSyncJournal(dir)
	if err != nil {
		t.Fatal(err)
	}
	kinds := []string{"note", "file", "setting", "note", "folder"}
	for i, kind := range kinds {
		if _, err := j.head("42", "VaultA", true, syncRevision{Kind: kind, Stamp: int64(1001 + i)}); err != nil {
			t.Fatal(err)
		}
	}
	origEpoch := j.epoch

	// Simulate clean server restart: epoch and bounded history survive.
	j2, err := newSyncJournal(dir)
	if err != nil {
		t.Fatal(err)
	}
	if j2.epoch != origEpoch {
		t.Fatalf("epoch changed across restart: want %s, got %s", origEpoch, j2.epoch)
	}
	rAll, err := j2.replay("42", "VaultA", origEpoch, 0)
	if err != nil || rAll.Inventory || rAll.Seq != 5 || len(rAll.Changes) != 5 {
		t.Fatalf("expected exact 5 replayed revisions after restart, got %+v err=%v", rAll, err)
	}
	for i, ch := range rAll.Changes {
		if ch.Seq != uint64(i+1) || ch.Kind != kinds[i] || ch.Stamp != int64(1001+i) {
			t.Fatalf("unexpected revision[%d]: %+v", i, ch)
		}
	}
	rTail, err := j2.replay("42", "VaultA", origEpoch, 3)
	if err != nil || rTail.Inventory || len(rTail.Changes) != 2 || rTail.Changes[0].Seq != 4 || rTail.Changes[1].Seq != 5 {
		t.Fatalf("expected tail revisions 4..5, got %+v err=%v", rTail, err)
	}

	// Continue advancing past a 256-entry block boundary and restart again.
	for i := 0; i < 255; i++ {
		if _, err := j2.head("42", "VaultA", true, syncRevision{Kind: "note", Stamp: int64(2000 + i)}); err != nil {
			t.Fatal(err)
		}
	}
	j3, err := newSyncJournal(dir)
	if err != nil {
		t.Fatal(err)
	}
	rRing, err := j3.replay("42", "VaultA", origEpoch, 4)
	if err != nil || rRing.Inventory || rRing.Seq != 260 || len(rRing.Changes) != replayLimit || rRing.Changes[0].Seq != 5 || rRing.Changes[replayLimit-1].Seq != 260 {
		t.Fatalf("expected 256-entry ring replay after block boundary restart, got seq=%d inv=%v len=%d err=%v", rRing.Seq, rRing.Inventory, len(rRing.Changes), err)
	}

	// Corrupt history file variants must safely fall back to Inventory: true.
	key := sha256.Sum256([]byte("42\x00VaultA"))
	histFile := filepath.Join(dir, hex.EncodeToString(key[:])+".hist.json")
	corruptCases := []struct {
		name string
		body []byte
	}{
		{"invalid_json", []byte("{corrupt")},
		{"wrong_epoch", mustMarshalJSON(t, persistedHistory{Epoch: "00000000000000000000000000000000", Seq: 260, Changes: []syncRevision{{Seq: 260, Kind: "note", Stamp: 3000}}})},
		{"non_contiguous", mustMarshalJSON(t, persistedHistory{Epoch: origEpoch, Seq: 260, Changes: []syncRevision{{Seq: 258, Kind: "note", Stamp: 3000}, {Seq: 260, Kind: "note", Stamp: 3001}}})},
		{"out_of_reserved_block", mustMarshalJSON(t, persistedHistory{Epoch: origEpoch, Seq: 999, Changes: []syncRevision{{Seq: 999, Kind: "note", Stamp: 3000}}})},
	}
	for _, tc := range corruptCases {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(histFile, tc.body, 0600); err != nil {
				t.Fatal(err)
			}
			jx, err := newSyncJournal(dir)
			if err != nil {
				t.Fatal(err)
			}
			res, err := jx.replay("42", "VaultA", origEpoch, 250)
			if err != nil || !res.Inventory || len(res.Changes) != 0 {
				t.Fatalf("case %s: expected safe Inventory fallback, got %+v err=%v", tc.name, res, err)
			}
		})
	}

	// Corrupt epoch file rotates cleanly and forces inventory for stale clients.
	if err := os.WriteFile(filepath.Join(dir, "epoch"), []byte("not-hex"), 0600); err != nil {
		t.Fatal(err)
	}
	j4, err := newSyncJournal(dir)
	if err != nil {
		t.Fatal(err)
	}
	if j4.epoch == origEpoch || !validEpoch(j4.epoch) {
		t.Fatalf("expected fresh valid epoch after corruption, got %q", j4.epoch)
	}
	resStale, err := j4.replay("42", "VaultA", origEpoch, 250)
	if err != nil || !resStale.Inventory {
		t.Fatalf("expected Inventory fallback for old epoch after rotation, got %+v err=%v", resStale, err)
	}
}

func mustMarshalJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestBoundReceipt(t *testing.T) {
	var b, other receiptBook
	now := time.Now()
	issue := func() string { return b.issue("1", "a", "origin", "x.md", now) }
	if issue() != "" {
		t.Fatal("legacy client got a receipt")
	}
	b.watch("1", "a")
	other.watch("1", "a")
	token := issue()
	b.watch("1", "a")
	if token == "" {
		t.Fatal("missing token")
	}
	if _, ok := other.consume("1", "a", token, now); ok {
		t.Fatal("cross-device")
	}
	if _, ok := b.consume("2", "a", token, now); ok {
		t.Fatal("cross-account")
	}
	if _, ok := b.consume("1", "b", token, now); ok {
		t.Fatal("cross-vault")
	}
	if r, ok := b.consume("1", "a", token, now); !ok || r.origin != "origin" || r.path != "x.md" {
		t.Fatal(r)
	}
	if _, ok := b.consume("1", "a", token, now); ok {
		t.Fatal("replay")
	}
	if _, ok := b.consume("1", "a", issue(), now.Add(time.Hour)); ok {
		t.Fatal("expired")
	}
	token = issue()
	b.watch("1", "b")
	b.watch("1", "a")
	if _, ok := b.consume("1", "a", token, now); ok {
		t.Fatal("stale watch")
	}
	for i := 0; i < 1024; i++ {
		if issue() == "" {
			t.Fatal(i)
		}
	}
	if issue() != "" {
		t.Fatal("overflow")
	}
	if b.issue("1", "a", "origin", "x.md", now.Add(time.Hour)) == "" {
		t.Fatal("expired entries block new receipts")
	}
}

func TestReplayBoundary(t *testing.T) {
	j, err := newSyncJournal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < replayLimit+1; i++ {
		if _, err := j.head("a", "v", true, syncRevision{Kind: "file", Stamp: 99}); err != nil {
			t.Fatal(err)
		}
	}
	h, err := j.replay("a", "v", j.epoch, 1)
	if err != nil || h.Inventory || len(h.Changes) != replayLimit || h.Changes[0].Seq != 2 || h.Changes[replayLimit-1].Seq != h.Seq {
		t.Fatal(h, err)
	}
	for _, after := range []uint64{0, h.Seq + 1} {
		if r, _ := j.replay("a", "v", j.epoch, after); !r.Inventory || len(r.Changes) != 0 {
			t.Fatal(r)
		}
	}
	if r, _ := j.replay("a", "v", "stale", h.Seq); !r.Inventory {
		t.Fatal(r)
	}
	if r, _ := j.replay("a", "v", j.epoch, h.Seq); r.Inventory || len(r.Changes) != 0 {
		t.Fatal(r)
	}
	j.head("a", "v", true)
	if r, _ := j.replay("a", "v", j.epoch, h.Seq); !r.Inventory {
		t.Fatal(r)
	}
}
