package tools

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"mime"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/kinwyb/buibuiCodex/internal/common"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
	"github.com/kinwyb/buibuiCodex/internal/files"
)

// SendFileTool 发送文件工具：允许模型调用工具把文件发送给用户。
type SendFileTool struct {
	bus    *common.MessageBus
	mapper *files.PathMapper
}

// NewSendFileTool 创建发送文件工具。
// mapper 用于把模型给出的容器路径还原成宿主机路径，可为 nil（不映射）。
func NewSendFileTool(bus *common.MessageBus, mapper *files.PathMapper) *SendFileTool {
	return &SendFileTool{bus: bus, mapper: mapper}
}

func (t *SendFileTool) Name() string { return "send_file" }

func (t *SendFileTool) Description() string {
	return "发送文件给用户。通过指定的文件路径发送文件，可选添加说明文字。"
}

func (t *SendFileTool) Parameters() ToolInput {
	return ToolInput{
		Type: "object",
		Properties: map[string]ToolProperties{
			"file_path": {
				Type:        "string",
				Description: "要发送的文件的绝对路径或者远程url地址",
			},
			"caption": {
				Type:        "string",
				Description: "文件说明文字（可选）",
			},
		},
		Required: []string{"file_path"},
	}
}

func (t *SendFileTool) Execute(ctx context.Context, state *common.AgentMessage, params map[string]any) (string, error) {
	if state == nil || state.Input == nil || t.bus == nil {
		return "", errors.New("send_file 缺少会话上下文")
	}
	containerPath, ok := params["file_path"].(string)
	if !ok || containerPath == "" {
		return "", fmt.Errorf("file_path 参数缺失或无效")
	}
	filePath := containerPath
	if !t.mapper.IsNoop() {
		filePath = t.mapper.ToHost(containerPath)
	}
	caption, _ := params["caption"].(string)

	var fileType messages.MediaType
	if !strings.HasPrefix(filePath, "http") {
		if _, err := os.Stat(filePath); os.IsNotExist(err) {
			return "", fmt.Errorf("文件不存在: %s", containerPath)
		}
		fileType = detectFileType(filePath)
	} else {
		u, err := url.Parse(filePath)
		if err != nil {
			return "", fmt.Errorf("文件地址解析失败: %w %s", err, containerPath)
		}
		fileType = detectFileType(u.Path)
	}

	mediaMeta := messages.NewMediaMetaData()
	mediaMeta.SetValue("caption", caption)
	return sendFileToUser(ctx, t.bus, state, messages.Media{
		Type:     fileType,
		URL:      filePath,
		Metadata: mediaMeta,
	})
}

// sendFileToUser 把一份媒体发给用户：普通会话直发当前渠道；
// 数字分身先发 Web 检测台（旁路观测，失败不影响结果），再投来源渠道。
func sendFileToUser(ctx context.Context, bus *common.MessageBus, state *common.AgentMessage, media messages.Media) (string, error) {
	if state == nil || state.Input == nil || state.Input.Sender == nil || bus == nil {
		return "", errors.New("发送文件缺少会话上下文")
	}
	request := state.BuildEvent()
	request.Message = &messages.Message{
		Media: []messages.Media{media},
	}

	sendFile := func(target *messages.Event) (*messages.InputMessage, error) {
		if target.Sender == nil {
			return nil, errors.New("发送目标缺失")
		}
		resp, err := bus.SyncEvent(ctx, messages.SyncEventTypeSendFile, target)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", target.Sender.Channel, err)
		}
		if resp == nil {
			return nil, fmt.Errorf("%s 不支持发送文件", target.Sender.Channel)
		}
		return resp, nil
	}

	if state.Input.Delegation == nil {
		resp, err := sendFile(request)
		if err != nil {
			return "", err
		}
		return resp.Content, nil
	}

	// Web 检测台只做旁路观测，失败不影响来源渠道的成功判定。
	if _, err := sendFile(request); err != nil {
		slog.Warn("send_file web observer failed", "channel", request.Sender.Channel,
			"chat_id", request.Sender.ChatID, "error", err)
	}
	origin := state.Input.Delegation.Origin
	if origin == nil {
		return "", errors.New("委派上下文缺少来源")
	}
	originSender := *request.Sender
	originSender.Channel = origin.Channel
	originSender.AccountID = origin.AccountID
	originSender.SenderID = origin.SenderID
	originSender.ChatID = origin.ChatID
	originRequest := *request
	originRequest.Sender = &originSender
	resp, err := sendFile(&originRequest)
	if err != nil {
		return "", fmt.Errorf("发送失败: %w", err)
	}
	return resp.Content, nil
}

// detectFileType 根据文件扩展名推断 Media 类型
func detectFileType(filePath string) messages.MediaType {
	ext := strings.ToLower(filepath.Ext(filePath))
	imageExts := map[string]bool{
		".jpg": true, ".jpeg": true, ".png": true, ".gif": true,
		".bmp": true, ".webp": true, ".svg": true, ".ico": true,
	}
	if imageExts[ext] {
		return messages.MediaTypeImage
	}
	if mimeType := mime.TypeByExtension(ext); strings.HasPrefix(mimeType, "image/") {
		return messages.MediaTypeImage
	}
	return messages.MediaTypeFile
}
