package channel

import (
	"context"
	"errors"
	"strings"

	"github.com/kinwyb/buibuiCodex/core/delegation"
	"github.com/kinwyb/buibuiCodex/core/twinrunner"
	"github.com/kinwyb/buibuiCodex/core/types"
)

// Delegator 是消息渠道向 Web 数字分身提交任务的窄接口。
//
// 具体实现由 WebSocket 服务提供；通道层不依赖连接、Hub 或协议细节。
type Delegator interface {
	Delegate(ctx context.Context, req types.DelegationRequest) (*types.DelegationResult, error)
	CancelLatest(ctx context.Context, executor types.ExecutorType, origin types.DelegationOrigin) (bool, error)
}

// TextSender 向通道主动发送一段最终文本。
type TextSender interface {
	SendText(ctx context.Context, chatID string, content string) error
}

// ApprovalResolver 处理来源渠道上的界面动作审批回执。
type ApprovalResolver interface {
	ResolveUIApproval(channel, chatID, senderID string, approvalID any, decision string) (bool, error)
}

// DigitalTwinSwitch 支持运行时启停数字分身的通道。
type DigitalTwinSwitch interface {
	SetDigitalTwinEnabled(enabled bool)
}

// DigitalTwinPolicySwitch 支持运行时替换完整数字分身策略的通道。
type DigitalTwinPolicySwitch interface {
	SetDigitalTwinPolicy(policy DigitalTwinPolicy)
}

// DigitalTwinPolicy 是各接入点共享的数字分流入站策略。
//
// 接入点只负责把渠道协议归一化成 InputMessage，并提供身份映射配置；
// 是否委派、拒绝提示和停止处理由 BaseChannel 统一完成。
type DigitalTwinPolicy struct {
	Enabled         bool
	Mode            types.DelegationMode
	PrivateChatOnly bool
	AllowedSenders  []string
	UserMap         map[string]string
}

func senderAllowed(allowed []string, senderID string) bool {
	if len(allowed) == 0 {
		return true
	}
	for _, item := range allowed {
		if strings.TrimSpace(item) == senderID {
			return true
		}
	}
	return false
}

func digitalTwinErrorText(err error) string {
	switch {
	case errors.Is(err, delegation.ErrDelegationDisabled):
		return "数字分身未启用"
	case errors.Is(err, delegation.ErrIdentityInvalid):
		return "未找到你的 Web 账号绑定，请联系管理员"
	case errors.Is(err, delegation.ErrTargetUnavailable), errors.Is(err, delegation.ErrExecutorUnavailable):
		return "当前没有在线数字分身，请先登录 Web 系统并开启分身模式"
	case errors.Is(err, delegation.ErrExecutorModeUnsupported):
		return "当前在线数字分身不支持可操作模式，请刷新 Web 系统后重试"
	case errors.Is(err, twinrunner.ErrTokenUnavailable):
		return "数字分身暂时不可用，请稍后再试"
	case errors.Is(err, twinrunner.ErrRunnerUnavailable),
		errors.Is(err, twinrunner.ErrRunnerOpenFailed),
		errors.Is(err, twinrunner.ErrRunnerCapacityExhausted),
		errors.Is(err, twinrunner.ErrRunnerReadyTimeout):
		return "数字分身启动失败，请稍后再试"
	default:
		return "数字分身暂时不可用，请稍后再试"
	}
}

// isScheduledInbound 判断消息是否由定时任务等内部触发源产生。
func isScheduledInbound(msg *types.InputMessage) bool {
	taskID, _ := msg.Metadata[types.MetadataScheduledTaskID].(string)
	return taskID != ""
}

func isStopCommand(content string) bool {
	switch strings.TrimSpace(strings.ToLower(content)) {
	case "停止", "stop", "/stop":
		return true
	default:
		return false
	}
}
