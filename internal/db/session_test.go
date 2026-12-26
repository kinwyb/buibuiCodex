package db

import (
	"context"
	"testing"
	"time"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func newTestSessionStorage(t *testing.T) *sessionStorage {
	t.Helper()
	dsn := "file:" + t.Name() + "?mode=memory&cache=shared"
	gdb, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatalf("打开内存数据库失败: %v", err)
	}
	s := newSessionStorage(gdb)
	s.Init()
	return s
}

func mustCreateTurn(t *testing.T, s *sessionStorage, turn *SessionTurn) {
	t.Helper()
	if err := s.db.Create(turn).Error; err != nil {
		t.Fatalf("插入轮次失败: %v", err)
	}
}

func seedTurns(t *testing.T, s *sessionStorage) time.Time {
	t.Helper()
	base := time.Now().Add(-3 * time.Hour)
	mustCreateTurn(t, s, &SessionTurn{SessionID: "s1", ReqID: "r1", ThreadID: "t1", TurnID: "u1", Agent: "codex", Question: "q1", Answer: "a1", IsCompleted: true, CreatedAt: base})
	mustCreateTurn(t, s, &SessionTurn{SessionID: "s1", ReqID: "r2", ThreadID: "t1", TurnID: "u2", Agent: "codex", Question: "q2", Answer: "a2", IsCompleted: true, CreatedAt: base.Add(time.Hour)})
	mustCreateTurn(t, s, &SessionTurn{SessionID: "s1", ReqID: "r3", ThreadID: "t2", Agent: "coder", Question: "q3", CreatedAt: base.Add(2 * time.Hour)})
	// 其他会话的数据不应被查出
	mustCreateTurn(t, s, &SessionTurn{SessionID: "s2", ReqID: "r4", ThreadID: "t3", CreatedAt: base})

	for _, th := range []SessionThread{
		{ThreadID: "t1", SessionID: "s1", Agent: "codex", CreateTime: base, LastUpdate: base.Add(time.Hour)},
		{ThreadID: "t2", SessionID: "s1", Agent: "coder", CreateTime: base.Add(2 * time.Hour), LastUpdate: base.Add(2 * time.Hour)},
	} {
		thread := th
		if err := s.db.Create(&thread).Error; err != nil {
			t.Fatalf("插入线程失败: %v", err)
		}
	}
	return base
}

func reqIDs(list []SessionTurn) []string {
	out := make([]string, 0, len(list))
	for _, item := range list {
		out = append(out, item.ReqID)
	}
	return out
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestTurnListBySession(t *testing.T) {
	s := newTestSessionStorage(t)
	seedTurns(t, s)

	list, err := s.TurnList(context.Background(), TurnQuery{SessionID: "s1", Limit: -1})
	if err != nil {
		t.Fatalf("查询失败: %v", err)
	}
	if got := reqIDs(list); !equalStrings(got, []string{"r1", "r2", "r3"}) {
		t.Fatalf("应按 seq 升序返回本会话全部轮次，实际 %v", got)
	}
}

func TestTurnListByThread(t *testing.T) {
	s := newTestSessionStorage(t)
	seedTurns(t, s)

	list, err := s.TurnList(context.Background(), TurnQuery{SessionID: "s1", ThreadID: "t1"})
	if err != nil {
		t.Fatalf("查询失败: %v", err)
	}
	if got := reqIDs(list); !equalStrings(got, []string{"r1", "r2"}) {
		t.Fatalf("应只返回 t1 的轮次，实际 %v", got)
	}
}

func TestTurnListLimitAndBeforeSeq(t *testing.T) {
	s := newTestSessionStorage(t)
	seedTurns(t, s)

	// limit 取最近 N 条，但返回仍是升序
	list, err := s.TurnList(context.Background(), TurnQuery{SessionID: "s1", Limit: 2})
	if err != nil {
		t.Fatalf("查询失败: %v", err)
	}
	if got := reqIDs(list); !equalStrings(got, []string{"r2", "r3"}) {
		t.Fatalf("limit 应取最近两条并升序返回，实际 %v", got)
	}

	// 用本页最新一条的 seq 作为游标，继续向前翻页
	before := list[len(list)-1].Seq
	prev, err := s.TurnList(context.Background(), TurnQuery{SessionID: "s1", BeforeSeq: before})
	if err != nil {
		t.Fatalf("翻页失败: %v", err)
	}
	if got := reqIDs(prev); !equalStrings(got, []string{"r1", "r2"}) {
		t.Fatalf("翻页应返回更早的 r1、r2，实际 %v", got)
	}
}

func TestTurnListSince(t *testing.T) {
	s := newTestSessionStorage(t)
	base := seedTurns(t, s)

	list, err := s.TurnList(context.Background(), TurnQuery{SessionID: "s1", Since: base.Add(90 * time.Minute)})
	if err != nil {
		t.Fatalf("查询失败: %v", err)
	}
	if got := reqIDs(list); !equalStrings(got, []string{"r3"}) {
		t.Fatalf("since 应只返回之后的轮次，实际 %v", got)
	}
}

func TestTurnListRequiresCondition(t *testing.T) {
	s := newTestSessionStorage(t)
	if _, err := s.TurnList(context.Background(), TurnQuery{}); err == nil {
		t.Fatal("缺少 sessionID 与 threadID 时应返回错误")
	}
}

func TestThreadList(t *testing.T) {
	s := newTestSessionStorage(t)
	seedTurns(t, s)

	threads, err := s.ThreadList(context.Background(), "s1")
	if err != nil {
		t.Fatalf("查询线程失败: %v", err)
	}
	if len(threads) != 2 || threads[0].ThreadID != "t1" || threads[1].ThreadID != "t2" {
		t.Fatalf("应按创建时间升序返回两个线程，实际 %+v", threads)
	}
}

func TestThreadDeleteHidesThreadAndTurns(t *testing.T) {
	s := newTestSessionStorage(t)
	seedTurns(t, s)
	ctx := context.Background()
	if err := s.TurnEventSave(ctx, &TurnEvent{
		ID: "e1", ThreadID: "t1", TurnID: "u1", Method: "item/completed", CreateTime: time.Now(),
	}); err != nil {
		t.Fatalf("写入轮次事件失败: %v", err)
	}

	if err := s.ThreadDelete(ctx, "s1", "t1"); err != nil {
		t.Fatalf("软删除线程失败: %v", err)
	}
	if thread := s.ThreadQueryByID(ctx, "t1"); thread != nil {
		t.Fatalf("已删除线程不应再被元信息查询命中: %+v", thread)
	}

	threads, err := s.ThreadList(ctx, "s1")
	if err != nil {
		t.Fatalf("查询线程失败: %v", err)
	}
	if len(threads) != 1 || threads[0].ThreadID != "t2" {
		t.Fatalf("会话线程列表应排除 isdel=1，实际 %+v", threads)
	}

	turns, err := s.TurnList(ctx, TurnQuery{SessionID: "s1", Limit: -1})
	if err != nil {
		t.Fatalf("查询会话轮次失败: %v", err)
	}
	if got := reqIDs(turns); !equalStrings(got, []string{"r3"}) {
		t.Fatalf("会话历史应排除已删除线程的轮次，实际 %v", got)
	}

	turns, err = s.TurnList(ctx, TurnQuery{ThreadID: "t1", Limit: -1})
	if err != nil {
		t.Fatalf("查询已删除线程轮次失败: %v", err)
	}
	if len(turns) != 0 {
		t.Fatalf("已删除线程不应再加载轮次，实际 %v", reqIDs(turns))
	}

	events, err := s.TurnEventList(ctx, TurnEventQuery{ThreadID: "t1"})
	if err != nil {
		t.Fatalf("查询已删除线程事件失败: %v", err)
	}
	if len(events) != 0 {
		t.Fatalf("已删除线程不应再加载回放事件，实际 %+v", events)
	}
	if thread := s.LastThread(ctx, "s1", "codex"); thread != nil {
		t.Fatalf("后续续聊不应复用已删除线程: %+v", thread)
	}
}

func TestThreadDeleteScopesSession(t *testing.T) {
	s := newTestSessionStorage(t)
	seedTurns(t, s)
	ctx := context.Background()

	if err := s.ThreadDelete(ctx, "s2", "t1"); err != nil {
		t.Fatalf("按错误会话删除不应报错: %v", err)
	}
	if thread := s.ThreadQueryByID(ctx, "t1"); thread == nil {
		t.Fatal("不同会话的删除条件不应命中其他会话的线程")
	}
}

func TestRequestSaveKeepsSessionID(t *testing.T) {
	s := newTestSessionStorage(t)
	if err := s.RequestSave(context.Background(), "s9", "r9", "问题", "codex", "", "", ""); err != nil {
		t.Fatalf("保存请求失败: %v", err)
	}
	list, err := s.TurnList(context.Background(), TurnQuery{SessionID: "s9"})
	if err != nil {
		t.Fatalf("查询失败: %v", err)
	}
	if len(list) != 1 || list[0].SessionID != "s9" || list[0].Question != "问题" {
		t.Fatalf("请求保存后应能按 sessionID 查到: %+v", list)
	}
}

func TestRequestSavePersistsTaskSource(t *testing.T) {
	s := newTestSessionStorage(t)
	if err := s.RequestSave(context.Background(), "s1", "r1", "问题", "codex", "wxcom:work", "bot-1", ""); err != nil {
		t.Fatalf("保存请求失败: %v", err)
	}
	list, err := s.TurnList(context.Background(), TurnQuery{SessionID: "s1"})
	if err != nil {
		t.Fatalf("查询失败: %v", err)
	}
	if len(list) != 1 || list[0].SourceChannel != "wxcom:work" || list[0].SourceAccountID != "bot-1" {
		t.Fatalf("任务来源未持久化: %+v", list)
	}
}

func TestRequestSavePersistsDelegation(t *testing.T) {
	s := newTestSessionStorage(t)
	delegation := `{"taskID":"r1","executor":"web","targetID":"twin-u1","mode":"action","origin":{"channel":"wxcom:bot","chatID":"wx-u1","senderID":"u1"}}`
	if err := s.RequestSave(context.Background(), "s1", "r1", "问题", "codex", "", "", delegation); err != nil {
		t.Fatalf("保存请求失败: %v", err)
	}
	list, err := s.TurnList(context.Background(), TurnQuery{SessionID: "s1"})
	if err != nil {
		t.Fatalf("查询失败: %v", err)
	}
	if len(list) != 1 || list[0].Delegation != delegation {
		t.Fatalf("数字分身委派上下文未持久化: %+v", list)
	}
	// 补写回答不应清空委派上下文
	if err := s.TurnSave(context.Background(), &SessionTurn{ReqID: "r1", Answer: "回答", IsCompleted: true}); err != nil {
		t.Fatalf("补写回答失败: %v", err)
	}
	list, err = s.TurnList(context.Background(), TurnQuery{SessionID: "s1"})
	if err != nil {
		t.Fatalf("查询失败: %v", err)
	}
	if len(list) != 1 || list[0].Delegation != delegation || list[0].Answer != "回答" {
		t.Fatalf("补写回答不应清空委派上下文: %+v", list)
	}
}

// TestTurnSaveKeepsExistingSessionID 锁定语义：
// manager 完成时只补 Answer，不应把 cdm 建 turn 时写入的 SessionID/ThreadID 清空。
// 实现依赖 gorm 的 Updates(struct) 跳过零值字段；若改成 Save 会整行覆盖，此用例会失败。
func TestTurnSaveKeepsExistingSessionID(t *testing.T) {
	s := newTestSessionStorage(t)
	ctx := context.Background()

	if err := s.RequestSave(ctx, "s1", "r1", "问题", "codex", "", "", ""); err != nil {
		t.Fatalf("保存请求失败: %v", err)
	}
	// 模拟 cdm 建 turn：写入 thread/session 关联
	if err := s.TurnSave(ctx, &SessionTurn{ReqID: "r1", TurnID: "u1", ThreadID: "t1", SessionID: "s1"}); err != nil {
		t.Fatalf("写入 turn 关联失败: %v", err)
	}
	// 模拟 manager 完成：不带 SessionID/ThreadID
	if err := s.TurnSave(ctx, &SessionTurn{ReqID: "r1", Answer: "回答", IsCompleted: true}); err != nil {
		t.Fatalf("补写回答失败: %v", err)
	}

	list, err := s.TurnList(ctx, TurnQuery{SessionID: "s1"})
	if err != nil {
		t.Fatalf("查询失败: %v", err)
	}
	if len(list) != 1 {
		t.Fatalf("应查到 1 条轮次，实际 %d", len(list))
	}
	got := list[0]
	if got.SessionID != "s1" || got.ThreadID != "t1" || got.TurnID != "u1" {
		t.Fatalf("补写回答不应清空关联字段: %+v", got)
	}
	if got.Answer != "回答" || !got.IsCompleted {
		t.Fatalf("回答未正确补写: %+v", got)
	}
}

func TestNormalizeLimit(t *testing.T) {
	cases := []struct {
		limit int
		want  int
	}{
		{0, DefaultTurnLimit},
		{-1, MaxTurnLimit},
		{10, 10},
		{MaxTurnLimit + 1, MaxTurnLimit},
	}
	for _, c := range cases {
		if got := (TurnQuery{Limit: c.limit}).NormalizeLimit(); got != c.want {
			t.Fatalf("limit=%d 应归一化为 %d，实际 %d", c.limit, c.want, got)
		}
	}
}

func TestTurnEventListFiltersAndOrders(t *testing.T) {
	s := newTestSessionStorage(t)
	ctx := context.Background()
	base := time.Now().Add(-time.Hour)

	// 同一轮里既有逐 token 的 delta，也有关键帧；回放只应拿到关键帧
	events := []TurnEvent{
		{ID: "e1", ThreadID: "t1", TurnID: "u1", Type: "notification", Method: "item/started", RawData: `{"item":{"id":"i1"}}`, CreateTime: base},
		{ID: "e2", ThreadID: "t1", TurnID: "u1", Type: "notification", Method: "item/reasoning/textDelta", RawData: `{"delta":"a"}`, CreateTime: base},
		{ID: "e3", ThreadID: "t1", TurnID: "u1", Type: "notification", Method: "item/completed", RawData: `{"item":{"id":"i1"}}`, CreateTime: base},
		{ID: "e4", ThreadID: "t1", TurnID: "u2", Type: "notification", Method: "item/completed", RawData: `{"item":{"id":"i2"}}`, CreateTime: base},
		{ID: "e5", ThreadID: "t2", TurnID: "u3", Type: "notification", Method: "item/completed", RawData: `{"item":{"id":"i3"}}`, CreateTime: base},
	}
	for i := range events {
		if err := s.TurnEventSave(ctx, &events[i]); err != nil {
			t.Fatalf("写入事件失败: %v", err)
		}
	}

	list, err := s.TurnEventList(ctx, TurnEventQuery{
		TurnIDs: []string{"u1", "u2"},
		Methods: []string{"item/started", "item/completed"},
	})
	if err != nil {
		t.Fatalf("查询事件失败: %v", err)
	}
	if len(list) != 3 {
		t.Fatalf("应只拿到 2 轮的关键帧共 3 条，实际 %d", len(list))
	}
	for i := 1; i < len(list); i++ {
		if list[i-1].Seq >= list[i].Seq {
			t.Fatalf("事件未按 seq 升序返回: %d >= %d", list[i-1].Seq, list[i].Seq)
		}
	}

	// 只取指定轮次，且不越界到其他线程
	for _, ev := range list {
		if ev.TurnID != "u1" && ev.TurnID != "u2" {
			t.Fatalf("查出了其他轮次的事件: %+v", ev)
		}
		if ev.Method == "item/reasoning/textDelta" {
			t.Fatalf("delta 应被 method 白名单过滤掉: %+v", ev)
		}
	}
}

func TestTurnEventListAfterSeq(t *testing.T) {
	s := newTestSessionStorage(t)
	ctx := context.Background()
	base := time.Now()
	for i := 0; i < 3; i++ {
		ev := &TurnEvent{ID: "e" + string(rune('a'+i)), ThreadID: "t1", TurnID: "u1", Method: "item/completed", CreateTime: base}
		if err := s.TurnEventSave(ctx, ev); err != nil {
			t.Fatalf("写入事件失败: %v", err)
		}
	}

	all, err := s.TurnEventList(ctx, TurnEventQuery{TurnIDs: []string{"u1"}})
	if err != nil {
		t.Fatalf("查询事件失败: %v", err)
	}
	if len(all) != 3 {
		t.Fatalf("应查到 3 条事件，实际 %d", len(all))
	}

	rest, err := s.TurnEventList(ctx, TurnEventQuery{TurnIDs: []string{"u1"}, AfterSeq: all[0].Seq})
	if err != nil {
		t.Fatalf("按游标查询失败: %v", err)
	}
	if len(rest) != 2 || rest[0].Seq <= all[0].Seq {
		t.Fatalf("afterSeq 应跳过已读事件: %+v", rest)
	}
}

func TestTurnEventUpsertIsIdempotent(t *testing.T) {
	s := newTestSessionStorage(t)
	ctx := context.Background()
	base := time.Now()

	event := &TurnEvent{
		ID:         "stable-id",
		ThreadID:   "t1",
		TurnID:     "u1",
		Method:     "item/completed",
		RawData:    `{"item":{"id":"i1","status":"inProgress"}}`,
		CreateTime: base,
	}
	if err := s.TurnEventUpsert(ctx, event); err != nil {
		t.Fatalf("首次写入失败: %v", err)
	}
	event.RawData = `{"item":{"id":"i1","status":"completed"}}`
	if err := s.TurnEventUpsert(ctx, event); err != nil {
		t.Fatalf("幂等更新失败: %v", err)
	}

	list, err := s.TurnEventList(ctx, TurnEventQuery{TurnIDs: []string{"u1"}})
	if err != nil {
		t.Fatalf("查询事件失败: %v", err)
	}
	if len(list) != 1 {
		t.Fatalf("稳定 ID 应更新而不是新增，实际 %d 条", len(list))
	}
	if list[0].RawData != event.RawData {
		t.Fatalf("事件内容未更新: %s", list[0].RawData)
	}
}

func TestTurnEventOpenTurns(t *testing.T) {
	s := newTestSessionStorage(t)
	ctx := context.Background()
	base := time.Now()

	events := []TurnEvent{
		{ID: "a1", ThreadID: "t1", TurnID: "u1", Method: "item/started", RawData: `{"item":{"id":"i1"}}`, CreateTime: base},
		{ID: "a2", ThreadID: "t1", TurnID: "u1", Method: "item/completed", RawData: `{"item":{"id":"other"}}`, CreateTime: base},
		{ID: "a3", ThreadID: "t1", TurnID: "u2", Method: "item/started", RawData: `{"item":{"id":"i2"}}`, CreateTime: base},
		{ID: "a4", ThreadID: "t1", TurnID: "u2", Method: "item/completed", RawData: `{"item":{"id":"i2"}}`, CreateTime: base},
		{ID: "a5", ThreadID: "t1", TurnID: "u3", Method: "item/completed", RawData: `{"item":{"id":"i3"}}`, CreateTime: base},
	}
	for i := range events {
		if err := s.TurnEventSave(ctx, &events[i]); err != nil {
			t.Fatalf("写入事件失败: %v", err)
		}
	}

	open, err := s.TurnEventOpenTurns(ctx, base.Add(-time.Minute), 10)
	if err != nil {
		t.Fatalf("扫描未完成轮次失败: %v", err)
	}
	if len(open) != 1 || open[0].ThreadID != "t1" || open[0].TurnID != "u1" {
		t.Fatalf("应只返回 u1，实际 %+v", open)
	}
}

func TestTurnEventDeleteByMethodsScopesTurn(t *testing.T) {
	s := newTestSessionStorage(t)
	ctx := context.Background()
	base := time.Now()

	events := []TurnEvent{
		{ID: "d1", ThreadID: "t1", TurnID: "u1", Method: "item/agentMessage/delta", RawData: `{"itemId":"i1","delta":"你"}`, CreateTime: base},
		{ID: "d2", ThreadID: "t1", TurnID: "u1", Method: "item/reasoning/textDelta", RawData: `{"itemId":"i1","delta":"想"}`, CreateTime: base},
		{ID: "k1", ThreadID: "t1", TurnID: "u1", Method: "item/completed", RawData: `{"item":{"id":"i1","type":"agentMessage","text":"你想"}}`, CreateTime: base},
		// 另一轮的增量不在清理范围内
		{ID: "d3", ThreadID: "t1", TurnID: "u2", Method: "item/agentMessage/delta", RawData: `{"itemId":"i2","delta":"保"}`, CreateTime: base},
		{ID: "k2", ThreadID: "t1", TurnID: "u2", Method: "item/completed", RawData: `{"item":{"id":"i2","type":"agentMessage","text":"保留"}}`, CreateTime: base},
	}
	for i := range events {
		if err := s.TurnEventSave(ctx, &events[i]); err != nil {
			t.Fatalf("写入事件失败: %v", err)
		}
	}

	deltas := []string{"item/agentMessage/delta", "item/reasoning/textDelta"}
	if err := s.TurnEventDeleteByMethods(ctx, "u1", deltas); err != nil {
		t.Fatalf("删除增量事件失败: %v", err)
	}

	left, err := s.TurnEventList(ctx, TurnEventQuery{TurnIDs: []string{"u1"}})
	if err != nil {
		t.Fatalf("查询事件失败: %v", err)
	}
	if len(left) != 1 || left[0].Method != "item/completed" {
		t.Fatalf("u1 应只剩 item/completed，实际 %+v", left)
	}

	other, err := s.TurnEventList(ctx, TurnEventQuery{TurnIDs: []string{"u2"}})
	if err != nil {
		t.Fatalf("查询事件失败: %v", err)
	}
	if len(other) != 2 {
		t.Fatalf("u2 的事件不应被清理，实际 %d 条: %+v", len(other), other)
	}
}

func TestTurnEventDeleteByMethodsRequiresScope(t *testing.T) {
	s := newTestSessionStorage(t)
	ctx := context.Background()
	ev := &TurnEvent{ID: "d1", ThreadID: "t1", TurnID: "u1", Method: "item/agentMessage/delta", CreateTime: time.Now()}
	if err := s.TurnEventSave(ctx, ev); err != nil {
		t.Fatalf("写入事件失败: %v", err)
	}

	// 任一条缺失都可能退化成无条件删除，必须原样保留数据
	if err := s.TurnEventDeleteByMethods(ctx, "", []string{"item/agentMessage/delta"}); err != nil {
		t.Fatalf("空 turnID 不应报错: %v", err)
	}
	if err := s.TurnEventDeleteByMethods(ctx, "u1", nil); err != nil {
		t.Fatalf("空 methods 不应报错: %v", err)
	}

	list, err := s.TurnEventList(ctx, TurnEventQuery{TurnIDs: []string{"u1"}})
	if err != nil {
		t.Fatalf("查询事件失败: %v", err)
	}
	if len(list) != 1 {
		t.Fatalf("缺少范围条件时不应删除任何数据，实际剩 %d 条", len(list))
	}
}

func TestTurnEventListRequiresScope(t *testing.T) {
	s := newTestSessionStorage(t)
	if _, err := s.TurnEventList(context.Background(), TurnEventQuery{}); err == nil {
		t.Fatal("缺少 turnID / threadID 时应报错，避免全表扫描")
	}
}

func TestTurnEventLimitNormalize(t *testing.T) {
	cases := []struct {
		limit int
		want  int
	}{
		{0, DefaultTurnEventLimit},
		{-1, MaxTurnEventLimit},
		{10, 10},
		{MaxTurnEventLimit + 1, MaxTurnEventLimit},
	}
	for _, c := range cases {
		if got := (TurnEventQuery{Limit: c.limit}).NormalizeLimit(); got != c.want {
			t.Fatalf("limit=%d 应归一化为 %d，实际 %d", c.limit, c.want, got)
		}
	}
}

// 对话列表必须只返回当前账号的线程：
// 这里特意放了 ws_alice 与 wsXalice 这类只差下划线/分隔符的会话键，
// 用来锁住「不能对 session_id 做 LIKE 前缀匹配」这条约束。
func TestThreadPageFiltersByAccount(t *testing.T) {
	s := newTestSessionStorage(t)
	ctx := context.Background()
	base := time.Now().Add(-time.Hour)

	sessions := []Session{
		{SessionID: "ws_alice_c1", Channel: "ws", AccountID: "alice", ChatID: "c1", CreateTime: base},
		{SessionID: "ws_bob_c1", Channel: "ws", AccountID: "bob", ChatID: "c1", CreateTime: base},
		// 若用 LIKE 'ws_alice_%' 匹配，下面这个会被误命中
		{SessionID: "ws-alice-c9", Channel: "ws", AccountID: "carol", ChatID: "c9", CreateTime: base},
	}
	for i := range sessions {
		if err := s.SessionSave(ctx, &sessions[i]); err != nil {
			t.Fatalf("写入会话失败: %v", err)
		}
	}

	threads := []SessionThread{
		{ThreadID: "t1", SessionID: "ws_alice_c1", Agent: "codex", CreateTime: base, LastUpdate: base.Add(3 * time.Minute)},
		{ThreadID: "t2", SessionID: "ws_bob_c1", Agent: "codex", CreateTime: base, LastUpdate: base.Add(2 * time.Minute)},
		{ThreadID: "t3", SessionID: "ws-alice-c9", Agent: "codex", CreateTime: base, LastUpdate: base.Add(time.Minute)},
	}
	for i := range threads {
		if err := s.ThreadSave(ctx, &threads[i]); err != nil {
			t.Fatalf("写入线程失败: %v", err)
		}
	}

	list, err := s.ThreadPage(ctx, ThreadQuery{Channel: "ws", AccountID: "alice"})
	if err != nil {
		t.Fatalf("查询对话列表失败: %v", err)
	}
	if len(list) != 1 || list[0].ThreadID != "t1" {
		t.Fatalf("应只返回 alice 自己的线程，实际 %+v", list)
	}

	if err := s.ThreadDelete(ctx, "ws_alice_c1", "t1"); err != nil {
		t.Fatalf("软删除线程失败: %v", err)
	}
	list, err = s.ThreadPage(ctx, ThreadQuery{Channel: "ws", AccountID: "alice"})
	if err != nil {
		t.Fatalf("删除后查询对话列表失败: %v", err)
	}
	if len(list) != 0 {
		t.Fatalf("对话列表应排除 isdel=1 的线程，实际 %+v", list)
	}
}

func TestThreadPageOrdersAndPaginates(t *testing.T) {
	s := newTestSessionStorage(t)
	ctx := context.Background()
	base := time.Now().Add(-time.Hour)

	if err := s.SessionSave(ctx, &Session{SessionID: "ws_alice_c1", Channel: "ws", AccountID: "alice", CreateTime: base}); err != nil {
		t.Fatalf("写入会话失败: %v", err)
	}
	// 两个线程的最后更新时间完全相同，用于验证复合游标不会漏项
	for _, th := range []SessionThread{
		{ThreadID: "t3", SessionID: "ws_alice_c1", CreateTime: base, LastUpdate: base.Add(time.Minute)},
		{ThreadID: "t2", SessionID: "ws_alice_c1", CreateTime: base, LastUpdate: base.Add(time.Minute)},
		{ThreadID: "t1", SessionID: "ws_alice_c1", CreateTime: base, LastUpdate: base},
	} {
		thread := th
		if err := s.ThreadSave(ctx, &thread); err != nil {
			t.Fatalf("写入线程失败: %v", err)
		}
	}

	page1, err := s.ThreadPage(ctx, ThreadQuery{AccountID: "alice", Limit: 2})
	if err != nil {
		t.Fatalf("查询失败: %v", err)
	}
	if len(page1) != 2 || page1[0].ThreadID != "t3" || page1[1].ThreadID != "t2" {
		t.Fatalf("应按 last_update 倒序并以 thread_id 兜底: %+v", page1)
	}

	// t3 与 t2 的 last_update 相同。用 (时间, "t3") 续拉时必须把 t2 也带出来，
	// 只按时间比较会把它漏掉——这正是复合游标的用途。
	page2, err := s.ThreadPage(ctx, ThreadQuery{
		AccountID:        "alice",
		Limit:            2,
		BeforeLastUpdate: page1[0].LastUpdate,
		BeforeThreadID:   "t3",
	})
	if err != nil {
		t.Fatalf("翻页失败: %v", err)
	}
	if len(page2) != 2 || page2[0].ThreadID != "t2" || page2[1].ThreadID != "t1" {
		t.Fatalf("时间相同的线程不应被漏掉，实际 %+v", page2)
	}

	// 继续用最后一条作游标，应取不到东西（已到末尾）
	page3, err := s.ThreadPage(ctx, ThreadQuery{
		AccountID:        "alice",
		Limit:            2,
		BeforeLastUpdate: page2[1].LastUpdate,
		BeforeThreadID:   page2[1].ThreadID,
	})
	if err != nil {
		t.Fatalf("翻页失败: %v", err)
	}
	if len(page3) != 0 {
		t.Fatalf("已到末尾，续拉应为空，实际 %+v", page3)
	}
}

func TestThreadSummaries(t *testing.T) {
	s := newTestSessionStorage(t)
	ctx := context.Background()
	base := time.Now().Add(-time.Hour)

	turns := []SessionTurn{
		{SessionID: "s1", ReqID: "r1", ThreadID: "t1", TurnID: "u1", Question: "第一问", Answer: "第一答", IsCompleted: true, CreatedAt: base},
		{SessionID: "s1", ReqID: "r2", ThreadID: "t1", TurnID: "u2", Question: "第二问", Answer: "第二答", IsCompleted: true, CreatedAt: base.Add(time.Minute)},
		{SessionID: "s1", ReqID: "r3", ThreadID: "t1", TurnID: "u3", Question: "第三问", Answer: "第三答", IsCompleted: false, CreatedAt: base.Add(2 * time.Minute)},
		{SessionID: "s1", ReqID: "r4", ThreadID: "t2", TurnID: "u4", Question: "另一个对话", Answer: "答", IsCompleted: true, CreatedAt: base},
	}
	for i := range turns {
		mustCreateTurn(t, s, &turns[i])
	}

	got, err := s.ThreadSummaries(ctx, []string{"t1", "t2"})
	if err != nil {
		t.Fatalf("查询摘要失败: %v", err)
	}

	t1 := got["t1"]
	if t1.Turns != 3 {
		t.Fatalf("轮次数量不符合预期: %d", t1.Turns)
	}
	if t1.FirstQuestion != "第一问" {
		t.Fatalf("标题应取首轮提问，实际 %q", t1.FirstQuestion)
	}
	if t1.LastQuestion != "第三问" || t1.LastAnswer != "第三答" {
		t.Fatalf("预览应取末轮，实际 %q / %q", t1.LastQuestion, t1.LastAnswer)
	}

	if t2 := got["t2"]; t2.Turns != 1 || t2.FirstQuestion != "另一个对话" {
		t.Fatalf("单轮对话摘要不符合预期: %+v", t2)
	}

	// 空列表不应触发查询，也不应报错
	empty, err := s.ThreadSummaries(ctx, nil)
	if err != nil {
		t.Fatalf("空列表不应报错: %v", err)
	}
	if len(empty) != 0 {
		t.Fatalf("空列表应返回空结果: %+v", empty)
	}
}

func TestThreadLimitNormalize(t *testing.T) {
	cases := []struct {
		limit int
		want  int
	}{
		{0, DefaultThreadLimit},
		{-1, MaxThreadLimit},
		{10, 10},
		{MaxThreadLimit + 1, MaxThreadLimit},
	}
	for _, c := range cases {
		if got := (ThreadQuery{Limit: c.limit}).NormalizeLimit(); got != c.want {
			t.Fatalf("limit=%d 应归一化为 %d，实际 %d", c.limit, c.want, got)
		}
	}
}

func TestSessionSearchMatchesChannelTypePrefix(t *testing.T) {
	s := newTestSessionStorage(t)
	ctx := context.Background()
	for _, session := range []*Session{
		{SessionID: "s-wx-1", Channel: "wxcom:bot", UserID: "u1", ChatID: "c1"},
		{SessionID: "s-wx-2", Channel: "wxcom:other", UserID: "u2", ChatID: "c2"},
		{SessionID: "s-tg", Channel: "telegram", UserID: "u3", ChatID: "c3"},
		{SessionID: "s-ws", Channel: "ws", UserID: "u1", ChatID: "c4"},
	} {
		if err := s.SessionSave(ctx, session); err != nil {
			t.Fatalf("保存会话失败: %v", err)
		}
	}

	got, err := s.SessionSearch(ctx, SessionSearchQuery{Channel: "wxcom"})
	if err != nil {
		t.Fatalf("按渠道类型筛选失败: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("按渠道类型应命中 2 个会话，实际 %d: %#v", len(got), got)
	}

	got, err = s.SessionSearch(ctx, SessionSearchQuery{Channel: "wxcom:bot"})
	if err != nil {
		t.Fatalf("按账号筛选失败: %v", err)
	}
	if len(got) != 1 || got[0].SessionID != "s-wx-1" {
		t.Fatalf("按账号应精确定位，实际 %#v", got)
	}
}

func TestLastThreadUsesThreadKey(t *testing.T) {
	s := newTestSessionStorage(t)
	ctx := context.Background()
	now := time.Now()

	// 普通会话：ThreadKey 为空时默认按 SessionID 存。
	if err := s.ThreadSave(ctx, &SessionThread{ThreadID: "t-main", SessionID: "s1", Agent: "codex", LastUpdate: now}); err != nil {
		t.Fatalf("写入普通线程失败: %v", err)
	}
	if err := s.ThreadSave(ctx, &SessionThread{ThreadID: "t-a", SessionID: "s1", ThreadKey: "delegation:a", Agent: "codex", LastUpdate: now}); err != nil {
		t.Fatalf("写入来源 A 线程失败: %v", err)
	}
	if err := s.ThreadSave(ctx, &SessionThread{ThreadID: "t-b", SessionID: "s1", ThreadKey: "delegation:b", Agent: "codex", LastUpdate: now.Add(time.Minute)}); err != nil {
		t.Fatalf("写入来源 B 线程失败: %v", err)
	}

	if got := s.ThreadQueryByID(ctx, "t-main"); got == nil || got.ThreadKey != "s1" {
		t.Fatalf("空 ThreadKey 应默认写入 SessionID: %+v", got)
	}
	cases := map[string]string{"s1": "t-main", "delegation:a": "t-a", "delegation:b": "t-b"}
	for key, want := range cases {
		thread := s.LastThread(ctx, key, "codex")
		if thread == nil || thread.ThreadID != want {
			t.Fatalf("LastThread(%q) = %+v, want %s", key, thread, want)
		}
	}
	if got := s.LastThread(ctx, "delegation:missing", "codex"); got != nil {
		t.Fatalf("未写入的作用域不应命中线程: %+v", got)
	}
}

func TestInitBackfillsThreadKey(t *testing.T) {
	s := newTestSessionStorage(t)
	ctx := context.Background()
	// 模拟升级前的数据：直接写库，thread_key 为空。
	if err := s.db.Create(&SessionThread{ThreadID: "t-old", SessionID: "s1", Agent: "codex", LastUpdate: time.Now()}).Error; err != nil {
		t.Fatalf("写入旧线程失败: %v", err)
	}
	s.Init()
	thread := s.LastThread(ctx, "s1", "codex")
	if thread == nil || thread.ThreadID != "t-old" || thread.ThreadKey != "s1" {
		t.Fatalf("旧数据应按 SessionID 回填 thread_key: %+v", thread)
	}
}
