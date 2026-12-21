package messages

// ToolType 工具类型，前端据此区分渲染样式
type ToolType string

const (
	ToolTypeCommand   ToolType = "command"
	ToolTypeWebSearch ToolType = "web_search"
	// ToolTypeFunction 本地动态工具（codex 的 dynamicToolCall），由本服务执行
	ToolTypeFunction ToolType = "function"
	// ToolTypeMCP MCP 工具（codex 的 mcpToolCall），由 codex 直连 MCP 服务执行，
	// 服务名放在 ToolCall.Extra["server"]
	ToolTypeMCP ToolType = "mcp"
)

// ToolCall 工具调用
type ToolCall struct {
	// ID 调用ID
	ID string `json:"id"`
	// Type 工具类型
	Type ToolType `json:"type"`
	// Name 工具名称
	Name string `json:"name"`
	// Params 工具参数
	Params string `json:"params"`
	// Result 工具输出
	Result string `json:"result"`
	// Extra is used to store extra information for the tool call.
	Extra *MetaData `json:"extra,omitempty"`
}
