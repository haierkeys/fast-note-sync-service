// Package synccursor protects incremental reads from writes that have picked
// a millisecond timestamp but have not committed in this server process yet.
package synccursor

import (
	"sync"
	"time"
)

var mu sync.Mutex
var active = make(map[int64]map[int64]int)

// BeginWrite registers a writer before it can assign UpdatedTimestamp.
// The returned function must run after the database callback returns.
// It is safe to call the returned function more than once.
func BeginWrite(uid int64) func() {
	mu.Lock()
	start := time.Now().UnixMilli()
	if active[uid] == nil {
		active[uid] = make(map[int64]int)
	}
	active[uid][start]++
	mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			mu.Lock()
			defer mu.Unlock()
			writers := active[uid]
			if writers == nil {
				return
			}
			writers[start]--
			if writers[start] <= 0 {
				delete(writers, start)
			}
			if len(writers) == 0 {
				delete(active, uid)
			}
		})
	}
}

// BeforeRead is sampled before the query. The next query uses strict >,
// so include the entire boundary millisecond, even with no active writer.
func BeforeRead(uid int64) int64 {
	mu.Lock()
	defer mu.Unlock()
	boundary := time.Now().UnixMilli()
	for start := range active[uid] {
		boundary = min(boundary, start)
	}
	return boundary - 1
}
