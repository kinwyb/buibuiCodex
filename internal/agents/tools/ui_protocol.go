package tools

import "encoding/json"

// 本文件定义界面工具与浏览器之间的 RPC 载荷。
//
// 载荷结构与 WebSocket 协议的 ui.request / ui.response 一一对应；放在工具包内，
// 让 tools 不反向依赖具体 ws 实现：ws 适配层实现 UITransport 时直接复用这些类型。

// 界面请求的操作码，与 UIRequestData.Op 一一对应。
const (
	uiOpObserve = "observe"
	uiOpAct     = "act"
	// uiOpNavigate 打开/切换页面：它是「去哪」，不是「操作当前页」，
	// 所以不需要 rev —— 跨页面的版本号没有意义。
	uiOpNavigate = "navigate"
	// uiOpScreenshot 按需把当前业务界面截图发给用户（不需要 rev：纯读）
	uiOpScreenshot = "screenshot"
)

// UIRequestData 服务端下发的界面操作请求。
type UIRequestData struct {
	// Op 操作类型：observe 取快照 | act 执行一条界面命令 | navigate 打开/切换页面 | screenshot 截当前界面
	Op string `json:"op"`
	// TargetID 数字分身任务的目标执行器；普通 Web 本地请求为空。
	TargetID string `json:"targetID,omitempty"`
	// Mode 数字分身页面操作模式；普通 Web 本地请求为空。
	Mode string `json:"mode,omitempty"`
	// Cmd act 要执行的命令 ID，取值必须来自最近一次快照的 actions[].id
	Cmd string `json:"cmd,omitempty"`
	// View navigate 的目标页面标识（菜单的 View 字段）
	View string `json:"view,omitempty"`
	// Query navigate 的检索词：只给 query 表示「搜菜单」，不导航
	Query string `json:"query,omitempty"`
	// Params act 的命令参数 / navigate 传给目标页面的参数，
	// 结构由页面自己的命令或页面入参决定
	Params json.RawMessage `json:"params,omitempty"`
	// Rev 期望的页面版本，来自最近一次快照；不匹配由前端拒绝并要求重新观察
	// （navigate 不使用：跨页面的版本没有意义）
	Rev int64 `json:"rev,omitempty"`
	// ConfirmToken 分身动作审批通过后重发 act 时携带的一次性令牌。
	// 由前端页面桥生成并登记，后端只透传。
	ConfirmToken string `json:"confirmToken,omitempty"`
	// SupportsApproval 后端是否支持 pendingApproval 审批流程。
	SupportsApproval bool `json:"supportsApproval,omitempty"`
}

// UIPendingApproval 页面桥返回的待审批动作描述。
//
// 分身模式下，已迁移的确认动作不再弹页面确认框：页面桥回 pendingApproval，
// 后端据此发 approval 并阻塞本轮；用户允许后带令牌重发同一条 ui_act。
type UIPendingApproval struct {
	// View 当前页面标识
	View string `json:"view,omitempty"`
	// ActionID 待执行的命令 ID
	ActionID string `json:"actionId"`
	// Title 审批标题
	Title string `json:"title"`
	// Summary 人类可读摘要（目标单号、影响范围、不可逆提示）
	Summary string `json:"summary"`
	// Danger 是否为高风险/不可逆动作
	Danger bool `json:"danger,omitempty"`
	// Target 结构化目标，由页面从真实选中行/表单合成
	Target json.RawMessage `json:"target,omitempty"`
	// Token 一次性审批令牌，批准后原样带回
	Token string `json:"token"`
	// ExpiresAt 过期时间戳（ms）
	ExpiresAt int64 `json:"expiresAt"`
}

// UIResponseData 浏览器回传的操作结果。
type UIResponseData struct {
	// OK 是否执行成功
	OK bool `json:"ok"`
	// Error 失败原因，OK=false 时必须有值，会原样交给模型
	Error string `json:"error,omitempty"`
	// Rev 执行后页面的版本号，供下一轮命令引用
	Rev int64 `json:"rev,omitempty"`
	// Snapshot 页面快照：observe / navigate 的返回，或 act 里声明 returns=full 的命令
	Snapshot json.RawMessage `json:"snapshot,omitempty"`
	// Result 命令自身的执行结果
	Result json.RawMessage `json:"result,omitempty"`
	// Patch 快照补丁：act 的默认回执（写命令只回变化的那几段，模型自己合进上一份快照）
	Patch json.RawMessage `json:"patch,omitempty"`
	// PendingApproval act 需要用户审批：本轮尚未执行，后端应发 approval 并阻塞，
	// 批准后带 confirmToken 重发同一条请求。
	PendingApproval *UIPendingApproval `json:"pendingApproval,omitempty"`
	// Screenshot op=screenshot 的返回：截图已上传文件服务，这里只带引用。
	Screenshot *UIScreenshotData `json:"screenshot,omitempty"`
}

// UIScreenshotData 界面截图的文件引用（op=screenshot 的返回）。
type UIScreenshotData struct {
	// FileID 文件服务里的标识
	FileID string `json:"fileID"`
	// Name 文件名
	Name string `json:"name,omitempty"`
	// Mime MIME 类型
	Mime string `json:"mime,omitempty"`
	// Size 字节数
	Size int64 `json:"size,omitempty"`
}
