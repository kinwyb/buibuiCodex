package messages

import "gitee.com/kinwyb/conv"

const (
	// MetaDataRequestID 请求ID
	MetaDataRequestID = "req_id"
	// MetaDataThreadID 指定要恢复的历史 thread。
	// 仅作为内部的投递提示，agent 读取后会直接在对应 thread 下开始新 turn。
	MetaDataThreadID = "thread_id"
	// MetaDataNoHistory 为 true 时不向新 thread 注入历史摘要
	MetaDataNoHistory = "no_history"
	// MetaDataLocale 指定本轮回复语言（如 en-US），agent 会注入一条本轮语言指令
	MetaDataLocale = "locale"
	// MetaDataTaskID 非空表示消息由定时任务触发，值为任务 ID。
	// 渠道入口据此区分系统触发与人工消息，例如不把任务内容当停止命令处理。
	MetaDataTaskID = "task_id"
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
	return m.threadID
}

func (m *MetaData) SetThreadID(threadID string) {
	m.threadID = threadID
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
	return m.taskID
}

func (m *MetaData) SetTaskID(taskID string) {
	m.taskID = taskID
}

func (m *MetaData) GetString(key string) string {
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
	return conv.ToInt(m.dataMap[key])
}

func (m *MetaData) GetBool(key string) bool {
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
		m.dataMap[key] = value
	}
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
	return m.GetString("fileName")
}

func (m *MediaMetaData) SetFileName(fileName string) {
	m.SetValue("fileName", fileName)
}
