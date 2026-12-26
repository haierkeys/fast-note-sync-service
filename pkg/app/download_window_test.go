package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestWindowCreditsAndResume(t *testing.T) {
	var r windowRegistry
	id := strings.Repeat("a", 36)
	const chunk = 1 << 20
	const size = 8*chunk + 43
	if r.open("v", id, size, chunk) != nil {
		t.Fatal("legacy client")
	}
	r.enable()
	if r.open("v", id, chunk, chunk) != nil {
		t.Fatal("small file")
	}
	w := r.open("v", id, size, chunk)
	if w == nil {
		t.Fatal("expected a window")
	}
	data := make([]byte, size)
	for i := range data {
		data[i] = byte(i * 13)
	}
	sum := sha256.Sum256(data[:chunk])
	good := hex.EncodeToString(sum[:])
	r.submit("other", chunkCredit{Session: id, Index: 0})
	r.submit("v", chunkCredit{Session: id, Index: -1})
	r.submit("v", chunkCredit{Session: id, Index: w.count})
	if len(w.jobs) != 0 {
		t.Fatal("invalid credits")
	}
	for _, i := range []int64{1, 1, 0, 3, 2, 4, 5, 6, 7, 8} {
		q := chunkCredit{Session: id, Index: i}
		if i == 0 {
			q.Digest = good
		}
		if i == 1 {
			q.Digest = strings.Repeat("0", 64)
		}
		r.submit("v", q)
	}
	if len(w.jobs) != 9 || w.first != 9 {
		t.Fatal(w.first, len(w.jobs))
	}
	var mu sync.Mutex
	seen := map[int]bool{}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	err := r.run(ctx, w, bytes.NewReader(data), func(packet []byte) error {
		mu.Lock()
		defer mu.Unlock()
		i := int(binary.BigEndian.Uint32(packet[36:40]))
		if string(packet[:36]) != id || seen[i] {
			return errors.New("unexpected header")
		}
		seen[i] = true
		if i == 0 && len(packet) != 40 {
			return errors.New("resume missed")
		}
		if i > 0 && !bytes.Equal(packet[40:], data[i*chunk:min(size, (i+1)*chunk)]) {
			return errors.New("wrong content")
		}
		return nil
	})
	if err != nil || len(seen) != 9 || len(r.active) > 0 {
		t.Fatal(err, len(seen))
	}
}
func TestWindowAbortAndTruncation(t *testing.T) {
	var r windowRegistry
	r.enable()
	id := strings.Repeat("b", 36)
	for _, cancelled := range []bool{true, false} {
		w := r.open("v", id, 8<<20, 1<<20)
		r.submit("v", chunkCredit{Session: id, Cancel: cancelled})
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		err := r.run(ctx, w, bytes.NewReader(nil), func([]byte) error { return errors.New("must not send") })
		cancel()
		if cancelled && !errors.Is(err, context.Canceled) || !cancelled && !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Fatal(err)
		}
	}
}
func TestUploadPrefixStopsAtGap(t *testing.T) {
	m := map[uint32]struct{}{0: {}, 2: {}, 3: {}}
	if n := ContiguousChunks(0, m); n != 1 {
		t.Fatal(n)
	}
	m[1] = struct{}{}
	if n := ContiguousChunks(1, m); n != 4 {
		t.Fatal(n)
	}
}
