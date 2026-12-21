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
