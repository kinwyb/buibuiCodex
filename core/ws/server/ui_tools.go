package server

import (
	"context"

	"github.com/kinwyb/buibuiCodex/core/ws/protocol"
	"github.com/kinwyb/buibuiCodex/internal/agents/tools"
)

// ToolsUITransport 返回 internal/agents/tools.UITransport 适配器。
// tools 包不依赖 ws 协议包，二者界面载荷字段一一对应，在 WebSocket 边界做转换。
func (s *Server) ToolsUITransport() tools.UITransport {
	return toolsUITransport{server: s}
}

type toolsUITransport struct {
	server *Server
}

func (t toolsUITransport) RequestChannel() string {
	return t.server.RequestChannel()
}

func (t toolsUITransport) Request(ctx context.Context, sessionID string, req *tools.UIRequestData) (*tools.UIResponseData, error) {
	resp, err := t.server.Request(ctx, sessionID, protocolUIRequest(req))
	if err != nil {
		return nil, err
	}
	return toolsUIResponse(resp), nil
}

func (t toolsUITransport) RequestTarget(ctx context.Context, sessionID, targetID string, req *tools.UIRequestData) (*tools.UIResponseData, error) {
	resp, err := t.server.RequestTarget(ctx, sessionID, targetID, protocolUIRequest(req))
	if err != nil {
		return nil, err
	}
	return toolsUIResponse(resp), nil
}

func protocolUIRequest(req *tools.UIRequestData) *protocol.UIRequestData {
	if req == nil {
		return nil
	}
	return &protocol.UIRequestData{
		Op:               req.Op,
		TargetID:         req.TargetID,
		Mode:             req.Mode,
		Cmd:              req.Cmd,
		View:             req.View,
		Query:            req.Query,
		Params:           req.Params,
		Rev:              req.Rev,
		ConfirmToken:     req.ConfirmToken,
		SupportsApproval: req.SupportsApproval,
	}
}

func toolsUIResponse(resp *protocol.UIResponseData) *tools.UIResponseData {
	if resp == nil {
		return nil
	}
	out := &tools.UIResponseData{
		OK:       resp.OK,
		Error:    resp.Error,
		Rev:      resp.Rev,
		Snapshot: resp.Snapshot,
		Result:   resp.Result,
		Patch:    resp.Patch,
	}
	if resp.PendingApproval != nil {
		pending := resp.PendingApproval
		out.PendingApproval = &tools.UIPendingApproval{
			View:      pending.View,
			ActionID:  pending.ActionID,
			Title:     pending.Title,
			Summary:   pending.Summary,
			Danger:    pending.Danger,
			Target:    pending.Target,
			Token:     pending.Token,
			ExpiresAt: pending.ExpiresAt,
		}
	}
	if resp.Screenshot != nil {
		out.Screenshot = &tools.UIScreenshotData{
			FileID: resp.Screenshot.FileID,
			Name:   resp.Screenshot.Name,
			Mime:   resp.Screenshot.Mime,
			Size:   resp.Screenshot.Size,
		}
	}
	return out
}
