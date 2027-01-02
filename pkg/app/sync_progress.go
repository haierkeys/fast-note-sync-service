package app

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

func progressID() string {
	var b [16]byte
	rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func validEpoch(s string) bool {
	if len(s) != 32 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

// Revision metadata only. Replay asks the existing conflict-aware delta queries
// for current state, never reapplies a stale write or deletion directly.
type syncRevision struct {
	Seq   uint64 `json:"seq"`
	Kind  string `json:"kind"`
	Stamp int64  `json:"stamp"`
}

const replayLimit = 256

type syncHead struct {
	Changes   []syncRevision `json:"changes,omitempty"`
	Inventory bool           `json:"inventory,omitempty"`
	Epoch     string         `json:"epoch"`
	Seq       uint64         `json:"seq"`
}

type persistedHistory struct {
	Delivered map[string]string `json:"delivered,omitempty"`
	Epoch     string            `json:"epoch"`
	Seq       uint64            `json:"seq"`
	Changes   []syncRevision    `json:"changes"`
}

type vaultJournalState struct {
	delivered map[string]string
	mu        sync.Mutex
	loaded    bool
	seq       uint64
	history   []syncRevision
}

// One writer per directory. Reserve counters in blocks so a burst of small writes
// doesn't require an fsync per edit. Epoch and bounded history snapshots survive
// clean restarts; missing or corrupt history falls back safely to inventory.
// This is a hint over the existing sync cursors, never a commit or a deletion log.
type syncJournal struct {
	dir, epoch string
	mu         sync.Mutex
	vaults     map[[32]byte]*vaultJournalState
}

func newSyncJournal(dir string) (*syncJournal, error) {
	if dir == "" {
		return nil, nil
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	epoch, err := loadOrCreateEpoch(dir)
	if err != nil {
		return nil, err
	}
	return &syncJournal{
		dir:    dir,
		epoch:  epoch,
		vaults: make(map[[32]byte]*vaultJournalState),
	}, nil
}

func loadOrCreateEpoch(dir string) (string, error) {
	epochPath := filepath.Join(dir, "epoch")
	b, err := os.ReadFile(epochPath)
	if err == nil {
		if candidate := strings.TrimSpace(string(b)); validEpoch(candidate) {
			return candidate, nil
		}
	} else if !os.IsNotExist(err) {
		return "", err
	}
	epoch := progressID()
	if err := writeFileAtomic(dir, epochPath, ".epoch-*", []byte(epoch), true); err != nil {
		return "", err
	}
	return epoch, nil
}

func writeFileAtomic(dir, targetPath, tempPattern string, data []byte, syncFile bool) error {
	f, err := os.CreateTemp(dir, tempPattern)
	if err != nil {
		return err
	}
	tmpName := f.Name()
	defer os.Remove(tmpName)
	_, err = f.Write(data)
	if err == nil && syncFile {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(tmpName, targetPath)
}

func (j *syncJournal) existingVaultState(key [32]byte) *vaultJournalState {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.vaults[key]
}

func (j *syncJournal) vaultState(key [32]byte) *vaultJournalState {
	j.mu.Lock()
	defer j.mu.Unlock()
	st := j.vaults[key]
	if st == nil {
		st = &vaultJournalState{}
		j.vaults[key] = st
	}
	return st
}

func (j *syncJournal) seqPath(key [32]byte) string {
	return filepath.Join(j.dir, hex.EncodeToString(key[:])+".seq")
}

func (j *syncJournal) histPath(key [32]byte) string {
	return filepath.Join(j.dir, hex.EncodeToString(key[:])+".hist.json")
}

// loadLocked populates st from disk if not already loaded. Must be called with st.mu held.
// Untouched vaults without a .seq file allocate no disk storage.
func (j *syncJournal) loadLocked(key [32]byte, st *vaultJournalState) error {
	if st.loaded {
		return nil
	}
	b, err := os.ReadFile(j.seqPath(key))
	if err != nil {
		if os.IsNotExist(err) {
			st.seq = 0
			st.loaded = true
			st.history = nil
			return nil
		}
		return err
	}
	reserved, err := strconv.ParseUint(strings.TrimSpace(string(b)), 10, 53)
	if err != nil || reserved%256 != 0 {
		return fmt.Errorf("invalid sync counter")
	}
	st.seq = reserved
	st.history = nil
	if reserved > 0 {
		if seq, hist, ok := j.loadHistory(key, reserved, st); ok {
			st.seq = seq
			st.history = hist
		}
	}
	st.loaded = true
	return nil
}

func (j *syncJournal) loadHistory(key [32]byte, reserved uint64, st *vaultJournalState) (uint64, []syncRevision, bool) {
	b, err := os.ReadFile(j.histPath(key))
	if err != nil {
		return 0, nil, false
	}
	var ph persistedHistory
	if err := json.Unmarshal(b, &ph); err != nil {
		return 0, nil, false
	}
	if ph.Epoch != j.epoch {
		return 0, nil, false
	}
	// reserved is always a positive multiple of 256; valid in-block seq is in (reserved-256, reserved].
	if ph.Seq == 0 || ph.Seq > reserved || reserved-ph.Seq >= 256 {
		return 0, nil, false
	}
	if len(ph.Changes) == 0 || len(ph.Changes) > replayLimit {
		return 0, nil, false
	}
	if ph.Changes[len(ph.Changes)-1].Seq != ph.Seq || ph.Changes[0].Seq == 0 {
		return 0, nil, false
	}
	for i := 1; i < len(ph.Changes); i++ {
		if ph.Changes[i].Seq != ph.Changes[i-1].Seq+1 {
			return 0, nil, false
		}
	}
	st.delivered = ph.Delivered
	return ph.Seq, ph.Changes, true
}

func (j *syncJournal) saveHistory(key [32]byte, seq uint64, history []syncRevision, delivered map[string]string) error {
	payload, err := json.Marshal(persistedHistory{
		Epoch:     j.epoch,
		Seq:       seq,
		Changes:   history,
		Delivered: delivered,
	})
	if err != nil {
		return err
	}
	if err := writeFileAtomic(j.dir, j.histPath(key), ".hist-*", payload, len(delivered) > 0); err != nil {
		return err
	}
	if len(delivered) > 0 {
		return syncJournalDir(j.dir)
	}
	return nil
}

func (j *syncJournal) head(uid, vault string, advance bool, changes ...syncRevision) (syncHead, error) {
	key := sha256.Sum256([]byte(uid + "\x00" + vault))
	var st *vaultJournalState
	if advance {
		st = j.vaultState(key)
	} else {
		st = j.existingVaultState(key)
		if st == nil {
			if _, err := os.Stat(j.seqPath(key)); err != nil {
				if os.IsNotExist(err) {
					return syncHead{Epoch: j.epoch, Seq: 0}, nil
				}
				return syncHead{}, err
			}
			st = j.vaultState(key)
		}
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	if err := j.loadLocked(key, st); err != nil {
		return syncHead{}, err
	}
	if advance {
		var r syncRevision
		if len(changes) > 0 {
			r = changes[0]
		}
		if err := j.appendLocked(key, st, r, st.delivered); err != nil {
			return syncHead{}, err
		}
	}
	return syncHead{Epoch: j.epoch, Seq: st.seq}, nil
}

// Publish the checkpoint and revision together. No new sequence is visible in
// memory until the strict snapshot has been installed and synced.
func (j *syncJournal) appendLocked(key [32]byte, st *vaultJournalState, r syncRevision, delivered map[string]string) error {
	if st.seq%256 == 0 {
		if st.seq+256 >= 1<<53 {
			return fmt.Errorf("sync counter exhausted")
		}
		if err := j.reserve(key, st.seq+256); err != nil {
			return err
		}
	}
	r.Seq = st.seq + 1
	history := st.history
	if len(history) == replayLimit {
		history = history[1:]
	}
	history = append(history, r)
	if err := j.saveHistory(key, r.Seq, history, delivered); err != nil {
		if len(delivered) > 0 {
			return err
		}
		_ = os.Remove(j.histPath(key))
	}
	st.history, st.seq, st.loaded, st.delivered = history, r.Seq, true, delivered
	return nil
}

func (j *syncJournal) reserve(key [32]byte, n uint64) error {
	return writeFileAtomic(j.dir, j.seqPath(key), ".reserve-*", []byte(strconv.FormatUint(n, 10)), true)
}

type pendingReceipt struct {
	origin, path, perm string
	until              time.Time
}

const maxWatchedVaultsPerConn = 64

type receiptBook struct {
	mu              sync.Mutex
	uid, vault      string
	receiptsEnabled bool
	pending         map[string]pendingReceipt
	watchedVaults   map[string]struct{}
}

func (b *receiptBook) watch(uid, vault string) {
	b.watchWithReceipts(uid, vault, true)
}

func (b *receiptBook) watchWithReceipts(uid, vault string, enableReceipts bool) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.uid != uid {
		b.uid = uid
		b.vault = ""
		b.pending = make(map[string]pendingReceipt)
		b.watchedVaults = nil
	}
	if b.watchedVaults == nil {
		b.watchedVaults = make(map[string]struct{})
	}
	if _, seen := b.watchedVaults[vault]; !seen {
		if len(b.watchedVaults) >= maxWatchedVaultsPerConn {
			return false
		}
		b.watchedVaults[vault] = struct{}{}
	}
	if b.vault != vault {
		b.vault = vault
		b.pending = make(map[string]pendingReceipt)
	}
	b.receiptsEnabled = enableReceipts
	if !enableReceipts && len(b.pending) > 0 {
		b.pending = make(map[string]pendingReceipt)
	}
	return true
}

func (b *receiptBook) watching(uid, vault string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return vault != "" && b.uid == uid && b.vault == vault
}

func (b *receiptBook) receiptsWatching(uid, vault string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return vault != "" && b.receiptsEnabled && b.uid == uid && b.vault == vault
}

func (b *receiptBook) issue(uid, vault, origin, path string, now time.Time) string {
	return b.issueWithPerm(uid, vault, origin, path, "", now)
}

func (b *receiptBook) issueWithPerm(uid, vault, origin, path, perm string, now time.Time) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.receiptsEnabled || b.uid != uid || b.vault != vault || vault == "" || path == "" || origin == "" {
		return ""
	}
	if len(b.pending) >= 1024 {
		for key, r := range b.pending {
			if !now.Before(r.until) {
				delete(b.pending, key)
			}
		}
		if len(b.pending) >= 1024 {
			return ""
		}
	}
	token := progressID()
	b.pending[token] = pendingReceipt{origin: origin, path: path, perm: perm, until: now.Add(30 * time.Minute)}
	return token
}

func (b *receiptBook) consume(uid, vault, token string, now time.Time) (pendingReceipt, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.receiptsEnabled || b.uid != uid || b.vault != vault {
		return pendingReceipt{}, false
	}
	r, ok := b.pending[token]
	delete(b.pending, token)
	return r, ok && now.Before(r.until)
}

// Snapshot up to current head under the vault lock. Missing or incomplete history
// falls back safely to inventory. Never acknowledge a partial prefix.
func (j *syncJournal) replay(uid, vault, epoch string, after uint64) (syncHead, error) {
	key := sha256.Sum256([]byte(uid + "\x00" + vault))
	st := j.existingVaultState(key)
	if st == nil {
		if _, err := os.Stat(j.seqPath(key)); err != nil {
			if os.IsNotExist(err) {
				h := syncHead{Epoch: j.epoch, Seq: 0}
				if epoch != h.Epoch || after > 0 {
					h.Inventory = true
				}
				return h, nil
			}
			return syncHead{}, err
		}
		st = j.vaultState(key)
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	if err := j.loadLocked(key, st); err != nil {
		return syncHead{}, err
	}
	h := syncHead{Epoch: j.epoch, Seq: st.seq}
	if epoch != h.Epoch || after > h.Seq || h.Seq-after > replayLimit {
		h.Inventory = true
		return h, nil
	}
	if after == h.Seq {
		return h, nil
	}
	for _, r := range st.history {
		if r.Seq <= after || r.Seq > h.Seq {
			continue
		}
		if r.Seq != after+1 || r.Stamp <= 1 || r.Kind == "" {
			break
		}
		h.Changes = append(h.Changes, r)
		after++
	}
	if after != h.Seq {
		h.Changes = nil
		h.Inventory = true
	}
	return h, nil
}
