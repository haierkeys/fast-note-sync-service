// Package writequeue provides Per-User Write Queue implementation
// Package writequeue 提供 Per-User Write Queue 实现
// Used to serialize SQLite write operations for the same identifier to solve "database is locked" issue
// 用于串行化同一标识的 SQLite 写操作，解决 "database is locked" 问题
package writequeue

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"go.uber.org/zap"
)

// Error definitions
// 错误定义
var (
	// ErrWriteQueueFull returned when write queue is full
	// ErrWriteQueueFull 当写队列已满时返回
	ErrWriteQueueFull = errors.New("write queue is full")
	// ErrWriteQueueClosed returned when write queue manager is closed
	// ErrWriteQueueClosed 当写队列管理器已关闭时返回
	ErrWriteQueueClosed = errors.New("write queue is closed")
	// ErrWriteTimeout returned when write operation timeout
	// ErrWriteTimeout 当写操作超时时返回
	ErrWriteTimeout = errors.New("write operation timeout")
)

// Config write queue configuration
// Config 写队列配置
type Config struct {
	// QueueCapacity per-queue capacity, default 100
	// QueueCapacity 每队列容量，默认 100
	QueueCapacity int
	// WriteTimeout write operation timeout, default 30 seconds
	// WriteTimeout 写操作超时时间，默认 30 秒
	WriteTimeout time.Duration
	// IdleTimeout idle cleanup timeout, default 10 minutes
	// IdleTimeout 空闲清理超时时间，默认 10 分钟
	IdleTimeout time.Duration
}

// DefaultConfig returns default configuration
// DefaultConfig 返回默认配置
func DefaultConfig() Config {
	return Config{
		QueueCapacity: 100,
		WriteTimeout:  30 * time.Second,
		IdleTimeout:   10 * time.Minute,
	}
}

// writeOp write operation
// writeOp 写操作
type writeOp struct {
	ctx    context.Context
	fn     func() error
	result chan error
}

// userWriteQueue single write queue
// userWriteQueue 单标识写队列
type userWriteQueue struct {
	key      string
	ch       chan writeOp
	lastUsed atomic.Int64
	closed   atomic.Bool
	workerWg sync.WaitGroup

	// pending counts operations accepted into this queue but not yet finished
	// executing (queued + running). It is incremented while holding Manager.mu at
	// enqueue time and decremented only after the op function returns, so
	// doCleanup can never observe a transient zero between dequeue and run.
	// pending 统计已入队但尚未执行完成的操作数（排队中 + 执行中）。在持有
	// Manager.mu 入队时递增，直到 op 函数返回后才递减，因此 doCleanup 不会
	// 在出队与开始执行之间的空隙观察到瞬时为零。
	pending atomic.Int32

	// stopOnce guarantees stopCh is closed at most once across doCleanup and Shutdown.
	// stopOnce 保证 doCleanup 与 Shutdown 并发时 stopCh 最多关闭一次。
	stopOnce sync.Once

	// Used to notify worker to stop
	// 用于通知 worker 停止
	stopCh chan struct{}

	// doneCh is closed by the worker goroutine only after all queued ops are
	// drained and the queue entry has been removed from Manager.queues.
	// doneCh 仅在 worker 排空所有已排队操作并从 Manager.queues 移除条目后关闭。
	doneCh chan struct{}
}

// stop notifies the worker to stop; it is safe to call more than once.
// stop 通知 worker 停止；多次调用安全。
func (q *userWriteQueue) stop() {
	q.stopOnce.Do(func() {
		close(q.stopCh)
	})
}

// Manager manages write queues for all identifiers
// Manager 管理所有标识的写队列
type Manager struct {
	config Config
	logger *zap.Logger

	queues sync.Map // map[string]*userWriteQueue

	ctx    context.Context
	cancel context.CancelFunc

	mu     sync.RWMutex
	closed bool

	// Cleanup goroutine control
	// 清理 goroutine 控制
	cleanupWg   sync.WaitGroup
	cleanupDone chan struct{}
}

// New creates write queue manager
// New 创建写队列管理器
// cfg: configuration, if nil use default configuration
// cfg: 配置，如果为 nil 则使用默认配置
// logger: zap logger, if nil use nop logger
// logger: zap 日志器，如果为 nil 则使用 nop logger
func New(cfg *Config, logger *zap.Logger) *Manager {
	if cfg == nil {
		defaultCfg := DefaultConfig()
		cfg = &defaultCfg
	}

	// Apply default values
	// 应用默认值
	if cfg.QueueCapacity <= 0 {
		cfg.QueueCapacity = 100
	}
	if cfg.WriteTimeout <= 0 {
		cfg.WriteTimeout = 30 * time.Second
	}
	if cfg.IdleTimeout <= 0 {
		cfg.IdleTimeout = 10 * time.Minute
	}

	if logger == nil {
		logger = zap.NewNop()
	}

	ctx, cancel := context.WithCancel(context.Background())

	m := &Manager{
		config:      *cfg,
		logger:      logger,
		ctx:         ctx,
		cancel:      cancel,
		closed:      false,
		cleanupDone: make(chan struct{}),
	}

	// Start idle queue cleanup goroutine
	// 启动空闲队列清理 goroutine
	m.cleanupWg.Add(1)
	go m.cleanupIdleQueues()

	m.logger.Info("write queue manager started",
		zap.Int("queueCapacity", cfg.QueueCapacity),
		zap.Duration("writeTimeout", cfg.WriteTimeout),
		zap.Duration("idleTimeout", cfg.IdleTimeout))

	return m
}

// Execute executes write operation
// Write operations will be executed serially, same identifier's write operations are processed in FIFO order
// Execute 执行写操作
// 写操作会被串行化执行，同一标识的写操作按 FIFO 顺序处理
func (m *Manager) Execute(ctx context.Context, key string, fn func() error) error {
	// Create write operation
	// 创建写操作
	result := make(chan error, 1)
	op := writeOp{
		ctx:    ctx,
		fn:     fn,
		result: result,
	}

	// Lookup/create queue and enqueue while holding m.mu. If the queue for this key
	// is being closed by idle cleanup, wait for its worker to exit completely before
	// creating a replacement, so per-key serial execution is preserved.
	// 在持有 m.mu 时查找/创建队列并入队。若该 key 的队列正被空闲清理关闭，
	// 等待其 worker 完全退出后再创建替代队列，保持同一 key 的串行执行。
	for {
		m.mu.Lock()
		if m.closed {
			m.mu.Unlock()
			return ErrWriteQueueClosed
		}

		var queue *userWriteQueue
		if v, ok := m.queues.Load(key); ok {
			candidate := v.(*userWriteQueue)
			if !candidate.closed.Load() {
				queue = candidate
			} else {
				// Queue is closing; wait for its worker to fully exit before replacing.
				// 队列正在关闭，等待其 worker 完全退出后再替换。
				doneCh := candidate.doneCh
				m.mu.Unlock()
				select {
				case <-doneCh:
					continue
				case <-ctx.Done():
					return ctx.Err()
				case <-m.ctx.Done():
					return ErrWriteQueueClosed
				}
			}
		}

		if queue == nil {
			// Create new queue
			// 创建新队列
			queue = &userWriteQueue{
				key:    key,
				ch:     make(chan writeOp, m.config.QueueCapacity),
				stopCh: make(chan struct{}),
				doneCh: make(chan struct{}),
			}
			queue.lastUsed.Store(time.Now().UnixNano())
			m.queues.Store(key, queue)

			// Start worker goroutine (lazy loading)
			// 启动 worker goroutine（懒加载）
			queue.workerWg.Add(1)
			go m.worker(queue)

			m.logger.Debug("created write queue for identifier",
				zap.String("key", key),
				zap.Int("capacity", m.config.QueueCapacity))
		}

		queue.lastUsed.Store(time.Now().UnixNano())

		// Count the op before it can be observed by the worker so idle cleanup
		// never sees a transient zero between dequeue and execution.
		// 在 op 可能被 worker 观察到之前先计数，避免空闲清理在出队与执行之间看到瞬时为零。
		queue.pending.Add(1)

		// Try submitting to queue
		// 尝试提交到队列
		select {
		case queue.ch <- op:
			// Operation submitted
			// 操作已提交
			m.mu.Unlock()
		default:
			// Queue full
			// 队列已满
			queue.pending.Add(-1)
			m.mu.Unlock()
			return ErrWriteQueueFull
		}
		break
	}

	// Wait for result or timeout
	// 等待结果或超时
	timeout := m.config.WriteTimeout
	if deadline, ok := ctx.Deadline(); ok {
		remaining := time.Until(deadline)
		if remaining < timeout {
			timeout = remaining
		}
	}

	select {
	case err := <-result:
		return err
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(timeout):
		return ErrWriteTimeout
	case <-m.ctx.Done():
		// The worker may have delivered the result right before shutdown;
		// prefer the completed result over reporting closed.
		// worker 可能在关闭前已交付结果，优先取已交付的结果。
		select {
		case err := <-result:
			return err
		default:
			return ErrWriteQueueClosed
		}
	}
}

// maxBatchDrain caps how many additional already-queued ops a worker will pull and
// execute back-to-back after handling the op that woke it up, before returning to
// select. This only saves the per-op channel-wakeup/scheduling overhead when a queue
// has a backlog; it does not merge ops into a single DB transaction. Ops still execute
// one at a time, in FIFO order, each with its own independent error/result.
// maxBatchDrain 限制 worker 在处理完唤醒它的那个 op 后，一次性连续拉取并执行的
// 已排队 op 上限，避免重新进入 select 的唤醒/调度开销（仅在队列有积压时生效）。
// 不会把多个 op 合并进同一个数据库事务；每个 op 仍然按 FIFO 顺序逐个独立执行，
// 各自拥有独立的 error/result。
const maxBatchDrain = 50

// worker worker goroutine handling single write queue
// worker 处理单队列的 worker goroutine
func (m *Manager) worker(queue *userWriteQueue) {
	defer func() {
		queue.closed.Store(true)
		// Remove the entry only on worker exit: until then Execute/Shutdown can
		// still observe the closing queue and wait for in-flight operations.
		// 仅在 worker 退出时移除条目：在此之前 Execute/Shutdown 仍能观察到
		// 正在关闭的队列并等待在飞操作。
		m.queues.Delete(queue.key)
		close(queue.doneCh)
		queue.workerWg.Done()

		m.logger.Debug("write queue worker stopped",
			zap.String("key", queue.key))
	}()

	for {
		select {
		case <-m.ctx.Done():
			// Manager closed, handle remaining operations
			// 管理器关闭，处理剩余操作
			m.drainQueue(queue)
			return
		case <-queue.stopCh:
			// Queue stopped
			// 队列被停止
			m.drainQueue(queue)
			return
		case op, ok := <-queue.ch:
			if !ok {
				return
			}
			m.executeOp(queue, op)
			// 非阻塞地把同一队列中已经排队等待的后续 op 一并执行掉（上限 maxBatchDrain-1），
			// 减少每个 op 都要重新进入 select 的调度开销；FIFO 顺序与逐 op 独立 error 隔离不变
			m.drainBatch(queue, maxBatchDrain-1)
		}
	}
}

// drainBatch non-blockingly pulls up to n already-queued ops and executes them one by
// one, in FIFO order. Stops early once the channel has no more ready ops.
// drainBatch 非阻塞地从队列中取出最多 n 个已排队的 op 并按 FIFO 顺序逐个执行。
// 一旦 channel 中暂无就绪 op 立即停止。
func (m *Manager) drainBatch(queue *userWriteQueue, n int) {
	for i := 0; i < n; i++ {
		select {
		case op, ok := <-queue.ch:
			if !ok {
				return
			}
			m.executeOp(queue, op)
		default:
			return
		}
	}
}

// executeOp executes single write operation
// executeOp 执行单个写操作
func (m *Manager) executeOp(queue *userWriteQueue, op writeOp) {
	defer func() {
		queue.lastUsed.Store(time.Now().UnixNano())
		queue.pending.Add(-1)
	}()

	queue.lastUsed.Store(time.Now().UnixNano())

	// Check if context is cancelled
	// 检查 context 是否已取消
	select {
	case <-op.ctx.Done():
		op.result <- op.ctx.Err()
		return
	default:
	}

	// Execute write operation
	// 执行写操作
	err := op.fn()

	// Send result
	// 发送结果
	select {
	case op.result <- err:
	default:
		// result channel is closed or full
		// result channel 已关闭或已满
	}
}

// drainQueue drains remaining operations in queue
// drainQueue 排空队列中的剩余操作
func (m *Manager) drainQueue(queue *userWriteQueue) {
	for {
		select {
		case op, ok := <-queue.ch:
			if !ok {
				return
			}
			m.executeOp(queue, op)
		default:
			return
		}
	}
}

// cleanupIdleQueues regularly cleans up idle queues
// cleanupIdleQueues 定期清理空闲队列
func (m *Manager) cleanupIdleQueues() {
	defer m.cleanupWg.Done()

	ticker := time.NewTicker(m.config.IdleTimeout / 2)
	defer ticker.Stop()

	for {
		select {
		case <-m.ctx.Done():
			return
		case <-m.cleanupDone:
			return
		case <-ticker.C:
			m.doCleanup()
		}
	}
}

// doCleanup performs one cleanup
// doCleanup 执行一次清理
func (m *Manager) doCleanup() {
	now := time.Now().UnixNano()
	idleThreshold := m.config.IdleTimeout.Nanoseconds()

	m.mu.Lock()
	defer m.mu.Unlock()

	if m.closed {
		return
	}

	m.queues.Range(func(keyObj, value interface{}) bool {
		key := keyObj.(string)
		queue := value.(*userWriteQueue)

		if queue.closed.Load() {
			return true
		}

		// Check if idle timeout and no queued or in-flight operations.
		// A queue with a long write still executing (already dequeued) is NOT idle,
		// so it must not be reclaimed.
		// 检查是否空闲超时且无排队或正在执行的操作。已出队但仍在执行的
		// 长写入不算空闲，不得回收。
		lastUsed := queue.lastUsed.Load()
		if now-lastUsed > idleThreshold && len(queue.ch) == 0 && queue.pending.Load() == 0 {
			m.logger.Debug("cleaning up idle write queue",
				zap.String("key", key),
				zap.Duration("idleTime", time.Duration(now-lastUsed)))

			// Mark closed and notify worker to stop.
			// Keep the entry in m.queues until the worker exits so concurrent
			// Execute calls wait on queue.doneCh before spawning a replacement
			// worker, preserving per-key serial execution.
			// 标记关闭并通知 worker 停止；条目保留在 m.queues 中直到 worker 退出，
			// 使并发 Execute 等待 queue.doneCh 后再创建替代 worker。
			queue.closed.Store(true)
			queue.stop()
		}
		return true
	})
}

// Shutdown closes write queue manager, waits for all operations to complete
// ctx is used to control shutdown timeout
// Shutdown 关闭写队列管理器，等待所有操作完成
// ctx 用于控制关闭超时
func (m *Manager) Shutdown(ctx context.Context) error {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil
	}
	m.closed = true
	m.mu.Unlock()

	m.logger.Info("write queue manager shutting down")

	// Stop cleanup goroutine
	// 停止清理 goroutine
	close(m.cleanupDone)

	// Wait for all workers to complete
	// 等待所有队列的 worker 完成
	done := make(chan struct{})
	go func() {
		// Notify all queues to stop
		// 通知所有队列停止
		m.queues.Range(func(key, value interface{}) bool {
			queue := value.(*userWriteQueue)
			if !queue.closed.Load() {
				queue.closed.Store(true)
				// stopOnce makes concurrent close from doCleanup and Shutdown safe.
				// stopOnce 使 doCleanup 与 Shutdown 的并发关闭安全。
				queue.stop()
			}
			return true
		})

		// Wait for all workers to complete
		// 等待所有 worker 完成
		m.queues.Range(func(key, value interface{}) bool {
			queue := value.(*userWriteQueue)
			queue.workerWg.Wait()
			return true
		})

		// Wait for cleanup goroutine to complete
		// 等待清理 goroutine 完成
		m.cleanupWg.Wait()

		close(done)
	}()

	select {
	case <-done:
		m.logger.Info("write queue manager shutdown completed")
		m.cancel()
		return nil
	case <-ctx.Done():
		m.logger.Warn("write queue manager shutdown timeout, forcing cancellation")
		m.cancel()
		return ctx.Err()
	}
}

// QueueCount returns current active queue count
// QueueCount 返回当前活跃队列数量
func (m *Manager) QueueCount() int {
	count := 0
	m.queues.Range(func(key, value interface{}) bool {
		queue := value.(*userWriteQueue)
		if !queue.closed.Load() {
			count++
		}
		return true
	})
	return count
}

// QueuedCount returns number of operations waiting in specific queue
// QueuedCount 返回指定队列中等待的操作数
func (m *Manager) QueuedCount(key string) int {
	if v, ok := m.queues.Load(key); ok {
		queue := v.(*userWriteQueue)
		return len(queue.ch)
	}
	return 0
}

// IsClosed returns if manager is closed
// IsClosed 返回管理器是否已关闭
func (m *Manager) IsClosed() bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.closed
}

// Metrics write queue manager metrics
// Metrics 写队列管理器指标
type Metrics struct {
	QueueCapacity int
	ActiveQueues  int
	IsClosed      bool
}

// GetMetrics gets current metrics
// GetMetrics 获取当前指标
func (m *Manager) GetMetrics() Metrics {
	m.mu.RLock()
	closed := m.closed
	m.mu.RUnlock()

	return Metrics{
		QueueCapacity: m.config.QueueCapacity,
		ActiveQueues:  m.QueueCount(),
		IsClosed:      closed,
	}
}
