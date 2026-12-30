package conn

import (
	"testing"
	"time"

	"github.com/kinwyb/buibuiCodex/core/ws/protocol"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
)

func TestHubDispatchBySession(t *testing.T) {
	h := NewHub()
	a := NewClient(Config{SendBuffer: 8}, nil, h, nil, Identity{UserID: "web"})
	b := NewClient(Config{SendBuffer: 8}, nil, h, nil, Identity{UserID: "web"})
	h.Add(a)
	h.Add(b)
	h.Subscribe(a, "s1")

	if n := h.Dispatch("s1", protocol.NewEnvelope(protocol.KindAgent, string(messages.EventMessageCompleted))); n != 1 {
		t.Fatalf("投递数量应为 1，实际 %d", n)
	}
	select {
	case raw := <-a.Outbound():
		env, body := protocol.DecodeEnvelope(raw)
		if body != nil {
			t.Fatalf("解析失败: %+v", body)
		}
		if env.Seq == 0 {
			t.Fatal("应设置全局序号")
		}
	default:
		t.Fatal("订阅者未收到消息")
	}
	select {
	case <-b.Outbound():
		t.Fatal("未订阅的连接不应收到消息")
	default:
	}

	if n := h.Dispatch("s2", protocol.NewEnvelope(protocol.KindAgent, string(messages.EventMessageCompleted))); n != 0 {
		t.Fatalf("无订阅者时应投递 0 条，实际 %d", n)
	}
}

func TestHubAssignsPrimaryAndTemporaryConnections(t *testing.T) {
	h := NewHub()
	primary := NewClient(Config{SendBuffer: 8}, nil, h, nil, Identity{
		UserID:   "web",
		ChatID:   "chat-a",
		ViewerID: "viewer-a",
	})
	temporary := NewClient(Config{SendBuffer: 8}, nil, h, nil, Identity{
		UserID:   "web",
		ChatID:   "chat-b",
		ViewerID: "viewer-b",
	})

	h.Add(primary)
	h.Add(temporary)

	if primary.Temporary() || primary.ChatID() != "chat-a" {
		t.Fatalf("第一个连接应为主连接: temporary=%v chatID=%s", primary.Temporary(), primary.ChatID())
	}
	if !temporary.Temporary() || temporary.ChatID() != "viewer-b" {
		t.Fatalf("后续连接应为临时连接: temporary=%v chatID=%s", temporary.Temporary(), temporary.ChatID())
	}
}

func TestHubTwinViewerNeverBecomesPrimary(t *testing.T) {
	h := NewHub()
	twin := NewClient(Config{SendBuffer: 8}, nil, h, nil, Identity{
		UserID:   "web",
		ChatID:   "chat-twin",
		ViewerID: "twin-web",
	})
	h.Add(twin)

	if !twin.Temporary() || twin.ChatID() != "twin-web" {
		t.Fatalf("数字分身页面应为临时连接: temporary=%v chatID=%s", twin.Temporary(), twin.ChatID())
	}

	human := NewClient(Config{SendBuffer: 8}, nil, h, nil, Identity{
		UserID:   "web",
		ChatID:   "chat-a",
		ViewerID: "viewer-a",
	})
	h.Add(human)
	if human.Temporary() || human.ChatID() != "chat-a" {
		t.Fatalf("人工页面应成为主连接: temporary=%v chatID=%s", human.Temporary(), human.ChatID())
	}
}

func TestHubKeepsPrimaryViewerDuringGracePeriod(t *testing.T) {
	h := NewHub()
	primary := NewClient(Config{SendBuffer: 8}, nil, h, nil, Identity{
		UserID:   "web",
		ChatID:   "chat-a",
		ViewerID: "viewer-a",
	})
	temporary := NewClient(Config{SendBuffer: 8}, nil, h, nil, Identity{
		UserID:   "web",
		ChatID:   "chat-b",
		ViewerID: "viewer-b",
	})
	h.Add(primary)
	h.Add(temporary)
	h.Remove(primary)

	if !temporary.Temporary() {
		t.Fatal("已连上的临时页面不应自动升级")
	}

	other := NewClient(Config{SendBuffer: 8}, nil, h, nil, Identity{
		UserID:   "web",
		ChatID:   "chat-c",
		ViewerID: "viewer-c",
	})
	h.Add(other)
	if !other.Temporary() {
		t.Fatal("主连接宽限期内，新页面应保持临时连接")
	}

	reconnected := NewClient(Config{SendBuffer: 8}, nil, h, nil, Identity{
		UserID:   "web",
		ChatID:   "chat-a",
		ViewerID: "viewer-a",
	})
	h.Add(reconnected)
	if reconnected.Temporary() || reconnected.ChatID() != "chat-a" {
		t.Fatalf("原主页面宽限期内重连应恢复主连接: temporary=%v chatID=%s", reconnected.Temporary(), reconnected.ChatID())
	}

	h.Remove(reconnected)
	h.mu.Lock()
	entry := h.primaryViewers["web"]
	entry.expiresAt = time.Now().Add(-time.Second)
	h.primaryViewers["web"] = entry
	h.mu.Unlock()

	next := NewClient(Config{SendBuffer: 8}, nil, h, nil, Identity{
		UserID:   "web",
		ChatID:   "chat-d",
		ViewerID: "viewer-d",
	})
	h.Add(next)
	if next.Temporary() {
		t.Fatal("宽限期过后，新连接应成为主连接")
	}
}

func TestHubClearsPrimaryViewerWhenLastConnectionCloses(t *testing.T) {
	h := NewHub()
	primary := NewClient(Config{SendBuffer: 8}, nil, h, nil, Identity{
		UserID:   "web",
		ChatID:   "chat-a",
		ViewerID: "viewer-a",
	})
	h.Add(primary)
	h.Remove(primary)

	next := NewClient(Config{SendBuffer: 8}, nil, h, nil, Identity{
		UserID:   "web",
		ChatID:   "chat-b",
		ViewerID: "viewer-b",
	})
	h.Add(next)
	if next.Temporary() {
		t.Fatal("该用户已无连接时，主连接标记应立即释放")
	}
}

func TestHubRemoveCleansSubscriptions(t *testing.T) {
	h := NewHub()
	c := NewClient(Config{SendBuffer: 8}, nil, h, nil, Identity{UserID: "web"})
	h.Add(c)
	h.Subscribe(c, "s1")
	if h.SessionCount() != 1 {
		t.Fatalf("会话数应为 1，实际 %d", h.SessionCount())
	}

	h.Remove(c)
	if h.Count() != 0 || h.SessionCount() != 0 {
		t.Fatalf("注销后应清空连接与会话: count=%d sessions=%d", h.Count(), h.SessionCount())
	}
}

func TestHubExecutorTakeoverAndRemove(t *testing.T) {
	h := NewHub()
	first := NewClient(Config{SendBuffer: 8}, nil, h, nil, Identity{
		UserID:   "web",
		ChatID:   "chat-a",
		ViewerID: "viewer-a",
	})
	second := NewClient(Config{SendBuffer: 8}, nil, h, nil, Identity{
		UserID:   "web",
		ChatID:   "chat-b",
		ViewerID: "viewer-b",
	})
	h.Add(first)
	h.Add(second)
	h.Subscribe(first, "ws_web_twin_viewer-a")

	previous, replaced := h.SetExecutor(first, ExecutorBinding{
		TargetID:  "viewer-a",
		SessionID: "ws_web_twin_viewer-a",
		Mode:      "read",
	})
	if replaced || previous.ClientID != "" {
		t.Fatalf("首个执行器不应替换旧绑定: %+v %v", previous, replaced)
	}
	if got := h.ClientIDForViewer("ws_web_twin_viewer-a", "viewer-a"); got != first.ID() {
		t.Fatalf("应能按会话和 viewerID 找到执行器，实际 %q", got)
	}
	if got := h.DispatchClient(first.ID(), protocol.NewEnvelope(protocol.KindSystem, "probe")); got != 1 {
		t.Fatalf("精确投递应成功，实际 %d", got)
	}

	previous, replaced = h.SetExecutor(second, ExecutorBinding{
		TargetID:  "viewer-b",
		SessionID: "ws_web_twin_viewer-b",
		Mode:      "read",
	})
	if !replaced || previous.ClientID != first.ID() || previous.TargetID != "viewer-a" {
		t.Fatalf("第二个执行器应接管第一个: previous=%+v replaced=%v", previous, replaced)
	}

	if binding, ok := h.ActiveExecutor("web"); !ok || binding.ClientID != second.ID() {
		t.Fatalf("活动执行器应切到第二个连接: %+v %v", binding, ok)
	}
	h.Remove(second)
	if _, ok := h.ActiveExecutor("web"); ok {
		t.Fatal("执行器断开后应自动清理")
	}
}

func TestHubClearExecutorOnlyByOwner(t *testing.T) {
	h := NewHub()
	owner := NewClient(Config{SendBuffer: 8}, nil, h, nil, Identity{UserID: "web", ViewerID: "a"})
	other := NewClient(Config{SendBuffer: 8}, nil, h, nil, Identity{UserID: "web", ViewerID: "b"})
	h.Add(owner)
	h.Add(other)
	h.SetExecutor(owner, ExecutorBinding{TargetID: "a", SessionID: "twin-a", Mode: "read"})

	if _, ok := h.ClearExecutor(other); ok {
		t.Fatal("非执行器连接不能清除活动执行器")
	}
	if _, ok := h.ClearExecutor(owner); !ok {
		t.Fatal("执行器应能清除自己")
	}
}

func TestHubNotifiesExecutorWatchers(t *testing.T) {
	h := NewHub()
	ch, stop := h.WatchExecutor("web")
	defer stop()

	c := NewClient(Config{SendBuffer: 8}, nil, h, nil, Identity{UserID: "web", ViewerID: "a"})
	h.Add(c)
	h.SetExecutor(c, ExecutorBinding{TargetID: "a", SessionID: "s1", Mode: "read"})
	select {
	case <-ch:
	case <-time.After(time.Second):
		t.Fatal("SetExecutor 未唤醒等待者")
	}

	h.ClearExecutor(c)
	select {
	case <-ch:
	case <-time.After(time.Second):
		t.Fatal("ClearExecutor 未唤醒等待者")
	}

	h.SetExecutor(c, ExecutorBinding{TargetID: "a", SessionID: "s1", Mode: "read"})
	<-ch
	h.Remove(c)
	select {
	case <-ch:
	case <-time.After(time.Second):
		t.Fatal("Remove 清理执行器后未唤醒等待者")
	}
}

func TestHubExecutorNotifyDoesNotBlockWhenUnread(t *testing.T) {
	h := NewHub()
	ch, stop := h.WatchExecutor("web")
	defer stop()
	c := NewClient(Config{SendBuffer: 8}, nil, h, nil, Identity{UserID: "web"})
	h.Add(c)

	h.SetExecutor(c, ExecutorBinding{TargetID: "a", SessionID: "s1"})
	h.SetExecutor(c, ExecutorBinding{TargetID: "a", SessionID: "s1"})
	h.ClearExecutor(c)
	select {
	case <-ch:
	default:
		t.Fatal("应保留至少一次待处理通知")
	}
}

func TestHubWatchExecutorStopRemovesListener(t *testing.T) {
	h := NewHub()
	ch, stop := h.WatchExecutor("web")
	stop()

	c := NewClient(Config{SendBuffer: 8}, nil, h, nil, Identity{UserID: "web"})
	h.Add(c)
	h.SetExecutor(c, ExecutorBinding{TargetID: "a", SessionID: "s1"})
	select {
	case <-ch:
		t.Fatal("取消监听后不应再收到通知")
	default:
	}
}

func TestHubBroadcast(t *testing.T) {
	h := NewHub()
	a := NewClient(Config{SendBuffer: 8}, nil, h, nil, Identity{UserID: "web"})
	b := NewClient(Config{SendBuffer: 8}, nil, h, nil, Identity{UserID: "web"})
	h.Add(a)
	h.Add(b)

	if n := h.Broadcast(protocol.NewEnvelope(protocol.KindNotice, "alert")); n != 2 {
		t.Fatalf("广播数量应为 2，实际 %d", n)
	}
	for _, c := range []*Client{a, b} {
		select {
		case <-c.Outbound():
		default:
			t.Fatal("广播未送达所有连接")
		}
	}
}

// 队列满时的取舍：先丢最旧的增量帧，关键帧优先拿到位置。
//
// 早期版本是「满就丢新帧」：浏览器稍一卡顿，一整轮的 delta 全被丢光，
// 界面只能等 message_completed 的全量文本才一次性刷出来 —— 看起来就是「不流式」。
func TestHubBackpressurePrefersLatestFrames(t *testing.T) {
	h := NewHub()
	c := NewClient(Config{SendBuffer: 1}, nil, h, nil, Identity{UserID: "web"})
	h.Add(c)
	h.Subscribe(c, "s1")

	// 塞满队列（1 条 delta）后再来一条 delta：挤掉最旧的，队列长度仍是 1，且不断开
	h.Dispatch("s1", protocol.NewEnvelope(protocol.KindAgent, string(messages.EventMessageDelta)))
	h.Dispatch("s1", protocol.NewEnvelope(protocol.KindAgent, string(messages.EventMessageDelta)))
	if n := h.Count(); n != 1 {
		t.Fatalf("丢弃增量帧时不应断开连接，当前连接数 %d", n)
	}
	if queued, dropped := c.out.stats(); queued != 1 || dropped != 1 {
		t.Fatalf("应保持 1 条排队、丢弃 1 条，实际 queued=%d dropped=%d", queued, dropped)
	}

	// 关键帧到达：同样先挤掉增量帧，不因为积压而断线
	h.Dispatch("s1", protocol.NewEnvelope(protocol.KindAgent, string(messages.EventMessageCompleted)))
	select {
	case <-c.done:
		t.Fatal("关键帧应挤掉增量帧让位，而不是断开连接")
	default:
	}

	// 队列里全是关键帧、腾不出位置时，才退回断开重连
	h.Dispatch("s1", protocol.NewEnvelope(protocol.KindAgent, string(messages.EventFinished)))
	select {
	case <-c.done:
	default:
		t.Fatal("队列里全是关键帧时，关键帧投递失败应触发连接关闭")
	}
}
