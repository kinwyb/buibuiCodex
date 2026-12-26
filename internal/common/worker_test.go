package common

import (
	"sync"
	"testing"
	"time"
)

type workerTestItem struct {
	key   string
	value int
}

func (i workerTestItem) Key() string {
	return i.key
}

func TestWorkerSameKeySerialInOrder(t *testing.T) {
	const total = 100

	var (
		mu        sync.Mutex
		got       []int
		active    int
		maxActive int
	)
	done := make(chan struct{})
	worker := NewWorker(func(item workerTestItem) {
		mu.Lock()
		active++
		if active > maxActive {
			maxActive = active
		}
		mu.Unlock()

		time.Sleep(time.Millisecond)

		mu.Lock()
		active--
		got = append(got, item.value)
		if len(got) == total {
			close(done)
		}
		mu.Unlock()
	})

	for i := 0; i < total; i++ {
		worker.Push(workerTestItem{key: "same", value: i})
	}
	worker.Start(4, 10)

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("等待任务处理超时")
	}
	worker.Close(false)

	if maxActive != 1 {
		t.Fatalf("相同 key 出现并发处理: maxActive=%d", maxActive)
	}
	if len(got) != total {
		t.Fatalf("处理数量 = %d, want %d", len(got), total)
	}
	for i, value := range got {
		if value != i {
			t.Fatalf("第 %d 条顺序错误: got %d", i, value)
		}
	}
}

func TestWorkerDifferentKeysRunConcurrently(t *testing.T) {
	started := make(chan string, 2)
	release := make(chan struct{})
	done := make(chan struct{}, 2)

	worker := NewWorker(func(item workerTestItem) {
		started <- item.key
		<-release
		done <- struct{}{}
	})
	worker.Start(2, 10)
	worker.Push(workerTestItem{key: "a"})
	worker.Push(workerTestItem{key: "b"})

	seen := make(map[string]bool)
	for len(seen) < 2 {
		select {
		case key := <-started:
			seen[key] = true
		case <-time.After(2 * time.Second):
			t.Fatalf("不同 key 未并发启动: seen=%v", seen)
		}
	}

	close(release)
	for i := 0; i < 2; i++ {
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("等待任务结束超时")
		}
	}
	worker.Close(false)
}

func TestWorkerHotKeyYieldsAfterBurst(t *testing.T) {
	const hotTotal = 100
	const yieldAfter = 1
	const burst = 3

	processed := make(chan string)
	stop := make(chan struct{})
	worker := NewWorker(func(item workerTestItem) {
		select {
		case processed <- item.key:
		case <-stop:
		}
	})
	defer func() {
		close(stop)
		worker.Close(false)
	}()

	worker.Start(1, burst)
	for i := 0; i < hotTotal; i++ {
		worker.Push(workerTestItem{key: "hot", value: i})
	}
	for i := 0; i < yieldAfter; i++ {
		if key := <-processed; key != "hot" {
			t.Fatalf("前 %d 条应处理 hot, got %s", yieldAfter, key)
		}
	}
	worker.Push(workerTestItem{key: "other"})

	position := yieldAfter
	for {
		select {
		case key := <-processed:
			position++
			if key != "other" {
				continue
			}
			if position > burst+1 {
				t.Fatalf("hot key 连续处理 %d 条后才切换到 other", position-1)
			}
			return
		case <-time.After(2 * time.Second):
			t.Fatal("等待 other 被处理超时")
		}
	}
}

func TestWorkerCloseWaitsForRunningAction(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})

	worker := NewWorker(func(workerTestItem) {
		close(started)
		<-release
	})
	worker.Start(1, 10)
	worker.Push(workerTestItem{key: "k"})

	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("任务未启动")
	}

	closed := make(chan struct{})
	go func() {
		worker.Close(false)
		close(closed)
	}()

	select {
	case <-closed:
		t.Fatal("Close 未等待执行中的任务")
	case <-time.After(50 * time.Millisecond):
	}
	close(release)

	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("Close 未返回")
	}
}

func TestWorkerCloseFlushesQueuedItems(t *testing.T) {
	const total = 50

	var (
		mu  sync.Mutex
		got int
	)
	first := make(chan struct{})
	worker := NewWorker(func(workerTestItem) {
		mu.Lock()
		got++
		n := got
		mu.Unlock()
		if n == 1 {
			close(first)
		}
		time.Sleep(time.Millisecond)
	})
	worker.Start(1, 3)

	for i := 0; i < total; i++ {
		worker.Push(workerTestItem{key: "k", value: i})
	}
	select {
	case <-first:
	case <-time.After(time.Second):
		t.Fatal("任务未启动")
	}

	worker.Close(true)

	mu.Lock()
	defer mu.Unlock()
	if got != total {
		t.Fatalf("flush 后处理数量 = %d, want %d", got, total)
	}
}

func TestWorkerCloseWithoutFlushDropsPending(t *testing.T) {
	const total = 50

	var (
		mu  sync.Mutex
		got int
	)
	started := make(chan struct{})
	release := make(chan struct{})
	worker := NewWorker(func(workerTestItem) {
		mu.Lock()
		got++
		n := got
		mu.Unlock()
		if n == 1 {
			close(started)
		}
		<-release
	})
	worker.Start(1, 3)

	for i := 0; i < total; i++ {
		worker.Push(workerTestItem{key: "k", value: i})
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("任务未启动")
	}

	closed := make(chan struct{})
	go func() {
		worker.Close(false)
		close(closed)
	}()

	deadline := time.Now().Add(time.Second)
	for {
		worker.mu.Lock()
		isClosed := worker.closed
		worker.mu.Unlock()
		if isClosed {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("Close 未进入关闭状态")
		}
		time.Sleep(time.Millisecond)
	}
	close(release)

	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("Close 未返回")
	}

	mu.Lock()
	defer mu.Unlock()
	if got != 1 {
		t.Fatalf("未 flush 时应只处理当前任务, got=%d", got)
	}
}

func TestWorkerDefaultUnlimitedPending(t *testing.T) {
	const total = 100

	var (
		mu        sync.Mutex
		processed int
	)
	done := make(chan struct{})
	worker := NewWorker(func(workerTestItem) {
		mu.Lock()
		processed++
		if processed == total {
			close(done)
		}
		mu.Unlock()
	})

	for i := 0; i < total; i++ {
		if !worker.Push(workerTestItem{key: "k", value: i}) {
			t.Fatalf("默认不限制排队，第 %d 条不应被拒绝", i)
		}
	}
	worker.Start(1, 10)

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("等待任务处理超时")
	}
	worker.Close(false)
}

func TestWorkerPendingLimitsPerKeyAndTotal(t *testing.T) {
	var (
		mu       sync.Mutex
		received []int
	)
	worker := NewWorker(func(item workerTestItem) {
		mu.Lock()
		received = append(received, item.value)
		mu.Unlock()
	}, WithWorkerLimits(WorkerLimits{MaxPendingPerKey: 2, MaxPendingTotal: 3}))

	// 单 key 上限 2：第 3 条被拒绝
	if !worker.Push(workerTestItem{key: "a", value: 1}) || !worker.Push(workerTestItem{key: "a", value: 2}) {
		t.Fatal("前两条应入队")
	}
	if worker.Push(workerTestItem{key: "a", value: 3}) {
		t.Fatal("超过单 key 上限应被拒绝")
	}
	// 全局上限 3：key b 只能再进一条
	if !worker.Push(workerTestItem{key: "b", value: 4}) {
		t.Fatal("第 3 条应入队")
	}
	if worker.Push(workerTestItem{key: "b", value: 5}) {
		t.Fatal("超过全局上限应被拒绝")
	}

	worker.Start(1, 10)
	worker.Close(true)

	mu.Lock()
	defer mu.Unlock()
	if len(received) != 3 {
		t.Fatalf("应只处理 3 条，实际 %v", received)
	}
}

func TestWorkerPendingLimitReleasesAfterPop(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseFn := func() { releaseOnce.Do(func() { close(release) }) }
	defer releaseFn()

	processed := make(chan int, 4)
	worker := NewWorker(func(item workerTestItem) {
		processed <- item.value
		if item.value == 1 {
			close(started)
			<-release
		}
	}, WithWorkerLimits(WorkerLimits{MaxPendingPerKey: 1}))
	worker.Start(1, 10)

	if !worker.Push(workerTestItem{key: "k", value: 1}) {
		t.Fatal("首条应入队")
	}
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("任务未开始")
	}
	// 运行中该 key 的排队数为 0：可再排 1 条，第 3 条被拒绝
	if !worker.Push(workerTestItem{key: "k", value: 2}) {
		t.Fatal("运行中应允许再排 1 条")
	}
	if worker.Push(workerTestItem{key: "k", value: 3}) {
		t.Fatal("超过单 key 上限应被拒绝")
	}

	releaseFn()
	if got := <-processed; got != 1 {
		t.Fatalf("第 1 条不符: %d", got)
	}
	select {
	case got := <-processed:
		if got != 2 {
			t.Fatalf("第 2 条不符: %d", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("等待第 2 条处理超时")
	}

	// 队列被消费后额度释放，可继续入队
	if !worker.Push(workerTestItem{key: "k", value: 4}) {
		t.Fatal("队列消费后应允许继续入队")
	}
	worker.Close(true)
	select {
	case got := <-processed:
		if got != 4 {
			t.Fatalf("第 4 条不符: %d", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("等待第 4 条处理超时")
	}
}

func TestWorkerRemoveDropsQueuedItemsOnly(t *testing.T) {
	var (
		mu  sync.Mutex
		got []int
	)
	started := make(chan struct{})
	release := make(chan struct{})
	done := make(chan struct{})
	worker := NewWorker(func(item workerTestItem) {
		if item.value == 1 {
			close(started)
			<-release
		}
		mu.Lock()
		got = append(got, item.value)
		if len(got) == 2 {
			close(done)
		}
		mu.Unlock()
	})
	for _, value := range []int{1, 2, 3} {
		worker.Push(workerTestItem{key: "k", value: value})
	}
	worker.Start(1, 10)

	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("等待首项开始执行超时")
	}
	if removed := worker.Remove("k", func(item workerTestItem) bool { return item.value == 2 }); removed != 1 {
		t.Fatalf("应移除 1 条排队任务，实际 %d", removed)
	}
	if removed := worker.Remove("k", func(item workerTestItem) bool { return item.value == 1 }); removed != 0 {
		t.Fatalf("正在执行的任务不应被 Remove 命中，实际 %d", removed)
	}
	close(release)

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("等待剩余任务处理超时")
	}
	worker.Close(true)

	mu.Lock()
	defer mu.Unlock()
	if len(got) != 2 || got[0] != 1 || got[1] != 3 {
		t.Fatalf("应只执行 1 和 3，实际 %v", got)
	}
}
