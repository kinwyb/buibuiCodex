package state

import (
	"testing"

	"github.com/kinwyb/buibuiCodex/cmd/app/internal/api"
)

func TestActivationNotice(t *testing.T) {
	tests := []struct {
		name   string
		result api.ActivationResult
		want   string
	}{
		{name: "restart", result: api.ActivationResult{PendingRestart: true}, want: "配置已激活，等待业务服务重启"},
		{name: "hot", result: api.ActivationResult{HotApplied: true}, want: "配置已热更新"},
		{name: "plain", result: api.ActivationResult{}, want: "配置已激活"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := activationNotice(tt.result); got != tt.want {
				t.Fatalf("activationNotice() = %q, want %q", got, tt.want)
			}
		})
	}
	if got := revisionActivationNotice(api.ActivationResult{ActiveRevision: 43, HotApplied: true}); got != "v43 已热更新" {
		t.Fatalf("revisionActivationNotice() = %q", got)
	}
}
