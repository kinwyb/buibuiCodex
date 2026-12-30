package messages

import (
	"encoding/json"
	"strings"

	"gitee.com/kinwyb/conv"
)

const (
	// MetaDataRequestID 请求ID
	MetaDataRequestID = "req_id"
	// MetaDataThreadID 指定要恢复的历史 thread。
	// 仅作为内部的投递提示，agent 读取后会直接在对应 thread 下开始新 turn。
	MetaDataThreadID = "thread_id"
	// MetaDataAutoThread 标记 thread_id 来自会话最近一次记录（不是调用方显式指定）。
	// codex.Agent 恢复失败且无 rollout 时，只有这类 thread 允许回退新建。
	MetaDataAutoThread = "auto_thread"
	// MetaDataNoHistory 为 true 时不向新 thread 注入历史摘要
	MetaDataNoHistory = "no_history"
	// MetaDataLocale 指定本轮回复语言（如 en-US），agent 会注入一条本轮语言指令
	MetaDataLocale = "locale"
	// MetaDataTaskID 非空表示消息由定时任务触发，值为任务 ID。
	// 渠道入口据此区分系统触发与人工消息，例如不把任务内容当停止命令处理。
	MetaDataTaskID = "task_id"
	// MetaDataRecoveryTurnID 会话恢复续跑时指定要挂回的原逻辑 turn（ParentTurnID/RootTurnID）。
	MetaDataRecoveryTurnID = "recovery_turn_id"
	// MetaDataTurnID 本次执行的 RunTurnID（agent 无关的语义键）。
	MetaDataTurnID = "turn_id"
	// MetaDataRootTurnID 逻辑 TurnID（首次问答的 turn ID，恢复后保持不变）。
	MetaDataRootTurnID = "root_turn_id"
	// MetaDataRawEventType 上游 agent 协议原始事件类型（如 notification / request）。
	MetaDataRawEventType = "raw_event_type"
	// MetaDataRawEventMethod 上游 agent 协议原始事件方法（如 item/started）。
	MetaDataRawEventMethod = "raw_event_method"
	// MetaDataRawData 上游 agent 协议原始事件载荷，用于 turn_events 落库与回放/恢复。
	MetaDataRawData = "raw_data"
	// MetaDataItemType 上游 agent 协议 item 类型（如 agentMessage）。
	MetaDataItemType = "item_type"
	// MetaDataTokenTotal / MetaDataTokenLast 事件 token 用量摘要。
	MetaDataTokenTotal = "token_total"
	MetaDataTokenLast  = "token_last"
	// MetaDataDelegationFallback 数字分身不可用时降级为普通助手的原因；空值表示本轮未降级。
	MetaDataDelegationFallback = "delegation_fallback"
	// MetaDataScreenshotSent 本轮是否已给用户发过界面截图：截图工具同一轮只发一次，防模型重复调用重复发送。
	MetaDataScreenshotSent = "screenshot_sent"
)

// MetaData 扩展信息
type MetaData struct {
	requestID string
	threadID  string
	noHistory bool
	locale    string
	taskID    string
	dataMap   map[string]any
}

func NewMetaData() *MetaData {
	return &MetaData{
		dataMap: make(map[string]any),
	}
}

func (m *MetaData) RequestID() string {
	return m.requestID
}

func (m *MetaData) SetRequestID(requestID string) {
	m.requestID = requestID
}

func (m *MetaData) ThreadID() string {
	if m == nil {
		return ""
	}
	return m.threadID
}

func (m *MetaData) SetThreadID(threadID string) {
	m.threadID = strings.TrimSpace(threadID)
}

func (m *MetaData) NoHistory() bool {
	return m.noHistory
}

func (m *MetaData) SetNoHistory(noHistory bool) {
	m.noHistory = noHistory
}

func (m *MetaData) Locale() string {
	return m.locale
}

func (m *MetaData) SetLocale(locale string) {
	m.locale = locale
}

func (m *MetaData) TaskID() string {
	if m == nil {
		return ""
	}
	return m.taskID
}

func (m *MetaData) SetTaskID(taskID string) {
	m.taskID = taskID
}

func (m *MetaData) GetString(key string) string {
	if m == nil {
		return ""
	}
	switch key {
	case MetaDataThreadID:
		return m.threadID
	case MetaDataLocale:
		return m.locale
	case MetaDataTaskID:
		return m.taskID
	case MetaDataRequestID:
		return m.requestID
	default:
		return conv.ToString(m.dataMap[key])
	}
}

func (m *MetaData) GetInt(key string) int {
	if m == nil {
		return 0
	}
	return conv.ToInt(m.dataMap[key])
}

func (m *MetaData) GetBool(key string) bool {
	if m == nil {
		return false
	}
	if key == MetaDataNoHistory {
		return m.noHistory
	}
	return conv.ToBool(m.dataMap[key])
}

func (m *MetaData) SetValue(key string, value any) {
	switch key {
	case MetaDataRequestID:
		m.SetRequestID(conv.ToString(value))
	case MetaDataThreadID:
		m.SetThreadID(conv.ToString(value))
	case MetaDataLocale:
		m.SetLocale(conv.ToString(value))
	case MetaDataTaskID:
		m.SetTaskID(conv.ToString(value))
	case MetaDataNoHistory:
		m.SetNoHistory(conv.ToBool(value))
	default:
		if m.dataMap == nil {
			m.dataMap = make(map[string]any)
		}
		m.dataMap[key] = value
	}
}

// Clone 复制一份元数据，供事件补充等场景独立修改，避免污染输入消息的元数据。
func (m *MetaData) Clone() *MetaData {
	if m == nil {
		return nil
	}
	clone := &MetaData{
		requestID: m.requestID,
		threadID:  m.threadID,
		noHistory: m.noHistory,
		locale:    m.locale,
		taskID:    m.taskID,
	}
	if len(m.dataMap) > 0 {
		clone.dataMap = make(map[string]any, len(m.dataMap))
		for k, v := range m.dataMap {
			clone.dataMap[k] = v
		}
	}
	return clone
}

// Map 返回扁平元数据快照，便于协议透传与遍历；没有内容时返回 nil。
func (m *MetaData) Map() map[string]any {
	if m == nil {
		return nil
	}
	out := make(map[string]any, len(m.dataMap)+5)
	for k, v := range m.dataMap {
		out[k] = v
	}
	if m.requestID != "" {
		out[MetaDataRequestID] = m.requestID
	}
	if m.threadID != "" {
		out[MetaDataThreadID] = m.threadID
	}
	if m.noHistory {
		out[MetaDataNoHistory] = true
	}
	if m.locale != "" {
		out[MetaDataLocale] = m.locale
	}
	if m.taskID != "" {
		out[MetaDataTaskID] = m.taskID
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// MarshalJSON 把元数据编成扁平 map，便于事件落库与协议透传。
func (m *MetaData) MarshalJSON() ([]byte, error) {
	if m == nil {
		return []byte("null"), nil
	}
	out := m.Map()
	if out == nil {
		out = map[string]any{}
	}
	return json.Marshal(out)
}

// UnmarshalJSON 从扁平 map 还原元数据。
func (m *MetaData) UnmarshalJSON(data []byte) error {
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	for k, v := range raw {
		m.SetValue(k, v)
	}
	return nil
}

// MediaMetaData 媒体扩展信息
type MediaMetaData = MetaData

func NewMediaMetaData() *MediaMetaData {
	return &MediaMetaData{
		dataMap: make(map[string]any),
	}
}

func (m *MediaMetaData) AesKey() string {
	return m.GetString("aeskey")
}

func (m *MediaMetaData) SetAesKey(key string) {
	m.SetValue("aeskey", key)
}

func (m *MediaMetaData) FileName() string {
	return m.GetString("filename")
}

func (m *MediaMetaData) SetFileName(fileName string) {
	m.SetValue("filename", fileName)
}
