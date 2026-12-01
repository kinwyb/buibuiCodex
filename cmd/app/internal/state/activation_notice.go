package state

import (
	"strconv"

	"github.com/kinwyb/buibuiCodex/cmd/app/internal/api"
)

func activationNotice(result api.ActivationResult) string {
	switch {
	case result.PendingRestart:
		return "配置已激活，等待业务服务重启"
	case result.HotApplied:
		return "配置已热更新"
	default:
		return "配置已激活"
	}
}

func revisionActivationNotice(result api.ActivationResult) string {
	prefix := "v" + strconv.FormatUint(result.ActiveRevision, 10)
	switch {
	case result.PendingRestart:
		return prefix + " 已激活，等待业务服务重启"
	case result.HotApplied:
		return prefix + " 已热更新"
	default:
		return prefix + " 已激活"
	}
}
