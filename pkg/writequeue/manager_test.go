package writequeue

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestManager_ExecuteSequential(t *testing.T) {
	manager := New(&Config{QueueCapacity: 10, WriteTimeout: time.Second}, nil)
	defer manager.Shutdown(context.Background())

	var counter atomic.Int32
	var sequentialCheck []int32

	// We submit 3 write jobs for the SAME identifier
	// Since write queue is per-user, they MUST execute one after another in FIFO
	err1 := manager.Execute(context.Background(), "user-1", func() error {
		sequentialCheck = append(sequentialCheck, counter.Add(1))
		return nil
	})
	assert.NoError(t, err1)

	err2 := manager.Execute(context.Background(), "user-1", func() error {
		sequentialCheck = append(sequentialCheck, counter.Add(1))
		return nil
	})
	assert.NoError(t, err2)

	assert.Equal(t, []int32{1, 2}, sequentialCheck)
}

func TestManager_MultipleUsers(t *testing.T) {
	manager := New(&Config{QueueCapacity: 10, WriteTimeout: time.Second}, nil)
	defer manager.Shutdown(context.Background())

	ch := make(chan bool, 2)

	// They don't block each other
	go func() {
		manager.Execute(context.Background(), "user-1", func() error {
			time.Sleep(50 * time.Millisecond)
			return nil
		})
		ch <- true
	}()

	go func() {
		manager.Execute(context.Background(), "user-2", func() error {
			time.Sleep(10 * time.Millisecond)
			return nil
		})
		ch <- true
	}()

	<-ch
	<-ch
	// It should reach here cleanly
}

func TestManager_Shutdown(t *testing.T) {
	manager := New(&Config{QueueCapacity: 10, WriteTimeout: time.Second}, nil)

	manager.Shutdown(context.Background())
	assert.True(t, manager.IsClosed())

	err := manager.Execute(context.Background(), "user-1", func() error { return nil })
	assert.Equal(t, ErrWriteQueueClosed, err)
}

func TestManager_IdleCleanupKeepsQueueWithInFlightWrite(t *testing.T) {
	m := New(&Config{QueueCapacity: 1, WriteTimeout: 5 * time.Second, IdleTimeout: time.Hour}, nil)
	defer m.Shutdown(context.Background())
	started, release := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	results := make(chan error, 2)
	var finished atomic.Bool
	go func() {
		results <- m.Execute(t.Context(), "user", func() error {
			close(started)
			<-release
			finished.Store(true)
			return nil
		})
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("first write did not start")
	}

	// Simulate an idle deadline while the channel is empty but the worker is busy.
	// 手动推进空闲判定，避免依赖后台定时器的调度时机。
	value, ok := m.queues.Load("user")
	require.True(t, ok)
	queue := value.(*userWriteQueue)
	expire := func() {
		queue.lastUsed.Store(time.Now().Add(-2 * time.Hour).UnixNano())
		m.doCleanup()
	}
	expire()
	require.False(t, queue.closed.Load(), "cleanup stopped a busy queue")
	go func() {
		results <- m.Execute(t.Context(), "user", func() error {
			assert.True(t, finished.Load(), "same-key writes overlapped")
			return nil
		})
	}()
	require.Eventually(t, func() bool { return m.QueuedCount("user") == 1 }, 2*time.Second, time.Millisecond)
	unblock()
	require.NoError(t, <-results)
	require.NoError(t, <-results)

	// 真正空闲后仍能回收，并继续接收同一用户的写入。
	require.Eventually(t, func() bool {
		expire()
		return m.QueueCount() == 0
	}, 2*time.Second, time.Millisecond)
	require.NoError(t, m.Execute(t.Context(), "user", func() error { return nil }))
}
