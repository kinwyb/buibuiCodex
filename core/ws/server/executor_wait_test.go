package server

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/kinwyb/buibuiCodex/core/delegation"
	"github.com/kinwyb/buibuiCodex/core/ws/conn"
	"github.com/kinwyb/buibuiCodex/core/ws/protocol"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
)

func TestWaitExecutorReturnsActiveImmediately(t *testing.T) {
	s := executorTestServer(t)
	c := conn.NewClient(conn.Config{SendBuffer: 8}, nil, s.hub, nil, conn.Identity{UserID: "u1", ViewerID: "viewer-a"})
	s.hub.Add(c)
	s.hub.SetExecutor(c, conn.ExecutorBinding{TargetID: "viewer-a", SessionID: "ws_u1_twin_viewer-a", Mode: "read"})

	if !s.HasActiveExecutor("u1") {
		t.Fatal("HasActiveExecutor 应返回 true")
	}
	binding, err := s.WaitExecutor(context.Background(), "u1", time.Second)
	if err != nil {
		t.Fatalf("WaitExecutor error = %v", err)
	}
	if binding.TargetID != "viewer-a" || binding.SessionID != "ws_u1_twin_viewer-a" {
		t.Fatalf("binding = %+v", binding)
	}
}

func TestWaitExecutorWakesOnExecutorReady(t *testing.T) {
	s := executorTestServer(t)
	type waitResult struct {
		binding conn.ExecutorBinding
		err     error
	}
	resultCh := make(chan waitResult, 1)
	go func() {
		binding, err := s.WaitExecutor(context.Background(), "u1", 2*time.Second)
		resultCh <- waitResult{binding: binding, err: err}
	}()

	time.Sleep(20 * time.Millisecond)
	select {
	case res := <-resultCh:
		t.Fatalf("executor 未 ready 前 WaitExecutor 不应返回: %+v", res)
	default:
	}

	page := dial(t, s, "?token=tk&viewerID=viewer-twin")
	_ = readHello(t, page)
	_ = sendExecutorReady(t, page, protocol.ExecutorReadyData{
		TargetID:      "viewer-twin",
		Mode:          "read",
		UIReady:       true,
		BridgeVersion: 1,
	})

	select {
	case res := <-resultCh:
		if res.err != nil {
			t.Fatalf("WaitExecutor error = %v", res.err)
		}
		if res.binding.TargetID != "viewer-twin" || res.binding.SessionID != "ws_u1_twin_viewer-twin" {
			t.Fatalf("binding = %+v", res.binding)
		}
	case <-time.After(time.Second):
		t.Fatal("executor.ready 后 WaitExecutor 未及时唤醒")
	}
}

func TestWaitExecutorTimeoutAndCancel(t *testing.T) {
	s := executorTestServer(t)
	if _, err := s.WaitExecutor(context.Background(), "u1", 20*time.Millisecond); !errors.Is(err, ErrWaitExecutorTimeout) {
		t.Fatalf("timeout error = %v, want ErrWaitExecutorTimeout", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(10 * time.Millisecond)
		cancel()
	}()
	if _, err := s.WaitExecutor(ctx, "u1", time.Second); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel error = %v, want context.Canceled", err)
	}
}

func TestValidateDelegationRequest(t *testing.T) {
	tests := []struct {
		name string
		req  messages.DelegationRequest
		want error
	}{
		{"empty user", messages.DelegationRequest{Content: "q"}, delegation.ErrIdentityInvalid},
		{"blank user", messages.DelegationRequest{UserID: "  ", Content: "q"}, delegation.ErrIdentityInvalid},
		{"empty content", messages.DelegationRequest{UserID: "u1"}, delegation.ErrContentRequired},
		{"blank content", messages.DelegationRequest{UserID: "u1", Content: "  "}, delegation.ErrContentRequired},
		{"invalid mode", messages.DelegationRequest{UserID: "u1", Content: "q", Mode: "write"}, delegation.ErrExecutorModeUnsupported},
		{"empty mode", messages.DelegationRequest{UserID: "u1", Content: "q"}, nil},
		{"read mode", messages.DelegationRequest{UserID: "u1", Content: "q", Mode: messages.DelegationModeRead}, nil},
		{"action mode", messages.DelegationRequest{UserID: "u1", Content: "q", Mode: messages.DelegationModeAction}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateDelegationRequest(tt.req)
			if !errors.Is(err, tt.want) {
				t.Fatalf("ValidateDelegationRequest() = %v, want %v", err, tt.want)
			}
		})
	}
}
