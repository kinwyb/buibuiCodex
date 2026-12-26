package common

import (
	"log/slog"
	"sync"
)

type WorkItem interface {
	// Key 任务标记
	Key() string
}

// defaultMaxBurstPerKey 未指定时单个 Key 连续处理的默认条数。
const defaultMaxBurstPerKey = 10

// WorkerLimits 是 Worker 的可选排队上限；零值表示不限制（默认行为）。
type WorkerLimits struct {
	// MaxPendingPerKey 单个 Key 最多排队的任务数（正在执行的不计入）；<=0 不限制。
	MaxPendingPerKey int
	// MaxPendingTotal 全局最多排队的任务数；<=0 不限制。
	MaxPendingTotal int
}

// WorkerOption 定制 Worker 的排队上限。
type WorkerOption func(*WorkerLimits)

// WithWorkerLimits 设置排队上限；零值不限制。
// 对齐旧 sessionSequence 的限流时使用 {MaxPendingPerKey: 32, MaxPendingTotal: 1024}。
func WithWorkerLimits(limits WorkerLimits) WorkerOption {
	return func(l *WorkerLimits) {
		*l = limits
	}
}

// Worker 按 Key 分区调度任务：相同 Key 串行且保序，不同 Key 并行处理。
type Worker[T WorkItem] struct {
	doAction func(item T)

	mu       sync.Mutex
	cond     *sync.Cond
	queues   map[string][]T
	ready    []string
	readySet map[string]bool
	running  map[string]bool

	started  bool
	closed   bool
	flush    bool
	maxBurst int
	limits   WorkerLimits
	pending  int
	wg       sync.WaitGroup
}

// NewWorker 创建任务调度器，Start 之前也可以先 Push。
// 默认不限制排队数量；需要对齐旧 sessionSequence 的限流时传 WithWorkerLimits。
func NewWorker[T WorkItem](doAction func(T), opts ...WorkerOption) *Worker[T] {
	var limits WorkerLimits
	for _, opt := range opts {
		if opt != nil {
			opt(&limits)
		}
	}
	w := &Worker[T]{
		doAction: doAction,
		queues:   make(map[string][]T),
		readySet: make(map[string]bool),
		running:  make(map[string]bool),
		limits:   limits,
	}
	w.cond = sync.NewCond(&w.mu)
	return w
}

// Start 启动 threads 个调度线程。
// threads <= 0 时按 1 处理；maxBurstPerKey <= 0 时使用默认值 10。
// 重复调用会被忽略。
func (w *Worker[T]) Start(threads, maxBurstPerKey int) {
	if threads <= 0 {
		threads = 1
	}
	if maxBurstPerKey <= 0 {
		maxBurstPerKey = defaultMaxBurstPerKey
	}

	w.mu.Lock()
	if w.started || w.closed {
		w.mu.Unlock()
		return
	}
	w.started = true
	w.maxBurst = maxBurstPerKey
	w.wg.Add(threads)
	w.mu.Unlock()

	for i := 0; i < threads; i++ {
		go w.loop()
	}
}

// Push 入队一条任务，返回是否入队成功。
// Worker 已关闭或排队数量达到配置上限时返回 false（默认不限制）。
func (w *Worker[T]) Push(item T) bool {
	key := item.Key()

	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return false
	}
	if w.limits.MaxPendingPerKey > 0 && len(w.queues[key]) >= w.limits.MaxPendingPerKey {
		return false
	}
	if w.limits.MaxPendingTotal > 0 && w.pending >= w.limits.MaxPendingTotal {
		return false
	}
	w.queues[key] = append(w.queues[key], item)
	w.pending++
	if w.running[key] || w.readySet[key] {
		return true
	}
	w.ready = append(w.ready, key)
	w.readySet[key] = true
	w.cond.Signal()
	return true
}

// Remove 移除指定 Key 下满足条件的排队任务（正在运行的任务不在队列里，不受影响），返回移除条数。
func (w *Worker[T]) Remove(key string, match func(T) bool) int {
	if match == nil {
		return 0
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	queue := w.queues[key]
	if len(queue) == 0 {
		return 0
	}
	kept := queue[:0]
	removed := 0
	for _, item := range queue {
		if match(item) {
			removed++
			continue
		}
		kept = append(kept, item)
	}
	if removed == 0 {
		return 0
	}
	w.pending -= removed
	if len(kept) == 0 {
		delete(w.queues, key)
	} else {
		w.queues[key] = kept
	}
	return removed
}

// Close 停止接收新任务并等待调度线程结束。
// flush=true 时先把已入队任务处理完；flush=false 时丢弃尚未开始的任务。
// 首次 Close 的 flush 决定排空还是丢弃，后续调用只等待。
func (w *Worker[T]) Close(flush bool) {
	w.mu.Lock()
	if !w.closed {
		w.closed = true
		w.flush = flush
		w.cond.Broadcast()
	}
	w.mu.Unlock()

	w.wg.Wait()
}

func (w *Worker[T]) loop() {
	defer w.wg.Done()
	for {
		key, ok := w.nextKey()
		if !ok {
			return
		}
		w.processKey(key)
	}
}

func (w *Worker[T]) nextKey() (string, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for {
		if w.closed && !w.flush {
			return "", false
		}
		if len(w.ready) > 0 {
			key := w.ready[0]
			w.ready = w.ready[1:]
			delete(w.readySet, key)
			w.running[key] = true
			return key, true
		}
		if w.closed && w.flush && len(w.queues) == 0 {
			return "", false
		}
		w.cond.Wait()
	}
}

func (w *Worker[T]) processKey(key string) {
	for i := 0; i < w.maxBurst; i++ {
		item, ok := w.popItem(key)
		if !ok {
			return
		}
		w.call(key, item)
	}
	w.requeue(key)
}

func (w *Worker[T]) popItem(key string) (T, bool) {
	var zero T

	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed && !w.flush {
		delete(w.running, key)
		return zero, false
	}
	queue := w.queues[key]
	if len(queue) == 0 {
		delete(w.queues, key)
		delete(w.running, key)
		if w.closed {
			w.cond.Broadcast()
		}
		return zero, false
	}
	item := queue[0]
	w.queues[key] = queue[1:]
	w.pending--
	return item, true
}

func (w *Worker[T]) requeue(key string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	delete(w.running, key)
	if len(w.queues[key]) == 0 {
		delete(w.queues, key)
		if w.closed {
			w.cond.Broadcast()
		}
		return
	}
	if (w.closed && !w.flush) || w.readySet[key] {
		return
	}
	w.ready = append(w.ready, key)
	w.readySet[key] = true
	w.cond.Signal()
}

func (w *Worker[T]) call(key string, item T) {
	defer func() {
		if r := recover(); r != nil {
			slog.Error("worker 处理任务 panic", "key", key, "panic", r)
		}
	}()
	w.doAction(item)
}
