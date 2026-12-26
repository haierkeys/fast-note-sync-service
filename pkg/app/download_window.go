package app

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"sync"
	"time"
)

// Only an authenticated FileChunkDownload can create a window. Credits
// select indices in that open file, never a path or byte range.
type chunkCredit struct {
	Session string `json:"session"`
	Index   int64  `json:"index"`
	Digest  string `json:"digest"`
	Cancel  bool   `json:"cancel"`
}
type DownloadWindow struct {
	vault, id          string
	size, chunk, count int64
	jobs               chan chunkCredit
	stop               chan struct{}
	first              int64
	seen               uint32
}
type windowRegistry struct {
	mu      sync.Mutex
	enabled bool
	active  map[string]*DownloadWindow
	slots   chan struct{}
}

func (r *windowRegistry) enable() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.enabled {
		r.enabled = true
		r.active = make(map[string]*DownloadWindow)
		r.slots = make(chan struct{}, 4)
	}
}
func (r *windowRegistry) open(vault, id string, size, chunk int64) *DownloadWindow {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.enabled || len(r.active) >= 4 || r.active[id] != nil || len(id) != 36 || size < 8<<20 || chunk < 64<<10 || chunk > 4<<20 || size <= chunk || (size-1)/chunk >= 1<<32 {
		return nil
	}
	w := &DownloadWindow{vault: vault, id: id, size: size, chunk: chunk, count: 1 + (size-1)/chunk, jobs: make(chan chunkCredit, 16), stop: make(chan struct{})}
	r.active[id] = w
	return w
}
func (r *windowRegistry) close(w *DownloadWindow) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.active[w.id] == w {
		delete(r.active, w.id)
		close(w.stop)
	}
}
func (r *windowRegistry) submit(vault string, q chunkCredit) {
	r.mu.Lock()
	defer r.mu.Unlock()
	w := r.active[q.Session]
	if w == nil || w.vault != vault {
		return
	}
	if q.Cancel {
		delete(r.active, w.id)
		close(w.stop)
		return
	}
	if q.Index < w.first || q.Index >= w.count || q.Index-w.first >= 32 {
		return
	}
	bit := uint32(1) << uint(q.Index-w.first)
	if w.seen&bit != 0 {
		return
	}
	select {
	case w.jobs <- q:
		w.seen |= bit
		for w.seen&1 != 0 {
			w.first++
			w.seen >>= 1
		}
	default: // malformed client exceeded the negotiated maximum of eight
	}
}

func (w *DownloadWindow) packet(file io.ReaderAt, q chunkCredit) ([]byte, error) {
	off := q.Index * w.chunk
	n := min(w.chunk, w.size-off)
	packet := make([]byte, 40+n)
	copy(packet, w.id)
	binary.BigEndian.PutUint32(packet[36:40], uint32(q.Index))
	if got, err := file.ReadAt(packet[40:], off); err != nil || int64(got) != n {
		return nil, io.ErrUnexpectedEOF
	}
	if len(q.Digest) == 64 {
		sum := sha256.Sum256(packet[40:])
		if hex.EncodeToString(sum[:]) == q.Digest {
			return packet[:40], nil
		}
	}
	return packet, nil
}

// Wait for workers before the caller closes the file. Socket writes still
// use the existing serialized transport. Limit outstanding reads per peer.
func (r *windowRegistry) run(ctx context.Context, w *DownloadWindow, file io.ReaderAt, send func([]byte) error) error {
	ctx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	defer func() { cancel(); wg.Wait(); r.close(w) }()
	done := make(chan error, 8)
	timer := time.NewTimer(90 * time.Second)
	defer timer.Stop()
	active := 0
	for completed := int64(0); completed < w.count; {
		var jobs <-chan chunkCredit
		if active < 4 {
			jobs = w.jobs
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-w.stop:
			return context.Canceled
		case <-timer.C:
			return errors.New("download credit timeout")
		case err := <-done:
			if err != nil {
				return err
			}
			active--
			completed++
			timer.Reset(90 * time.Second)
		case q := <-jobs:
			active++
			wg.Add(1)
			go func() {
				defer wg.Done()
				select {
				case r.slots <- struct{}{}:
				case <-ctx.Done():
					return
				}
				defer func() { <-r.slots }()
				packet, err := w.packet(file, q)
				if ctx.Err() != nil {
					return
				}
				if err == nil {
					err = send(packet)
				}
				done <- err
			}()
		}
	}
	return nil
}

// ContiguousChunks runs under the upload's existing mutex, after WriteAt.
// A completed out-of-order chunk must never move the checkpoint over a hole.
func ContiguousChunks(start int64, chunks map[uint32]struct{}) int64 {
	for start < int64(len(chunks)) {
		if _, ok := chunks[uint32(start)]; !ok {
			break
		}
		start++
	}
	return start
}
