// UIScreenshotTool 按需把当前界面截图发给用户。
//
// 触发权在用户：用户说「看看界面」「截个图」时模型才调用；图片只发给用户看，
// 模型拿不到图片内容 —— 要观察页面结构或数据仍然用 ui_observe。
// 单独成组（screenshot），不混进 ui 工具组：三个界面操作工具已成熟，截图先独立演进。

package tools

import (
	"context"
	"errors"

	"github.com/kinwyb/buibuiCodex/internal/common"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
)

// UIScreenshotTool 把当前业务界面截图发给用户。
type UIScreenshotTool struct {
	bridge *UIBridge
}

// ScreenshotGroup 返回按需截图工具组。
func ScreenshotGroup(bridge *UIBridge) *ToolGroup {
	return &ToolGroup{
		Namespace: "screenshot",
		Desc:      "按需把用户当前看到的界面截图发给用户",
		Tools:     []Tool{&UIScreenshotTool{bridge: bridge}},
	}
}

func (t *UIScreenshotTool) Name() string { return "screenshot" }

func (t *UIScreenshotTool) Description() string {
	return "把用户当前看到的业务界面截图发给他。只在用户明确想看界面、要求截图时调用一次；" +
		"图片直接发给用户，你自己看不到图片内容 —— 要观察页面结构或数据仍然用 ui_observe，不要用截图代替。"
}

func (t *UIScreenshotTool) Parameters() ToolInput {
	return ToolInput{
		Type: "object",
		Properties: map[string]ToolProperties{
			"caption": {
				Type:        "string",
				Description: "随截图一起发出的说明文字（可选）",
			},
		},
	}
}

func (t *UIScreenshotTool) Execute(ctx context.Context, state *common.AgentMessage, params map[string]any) (string, error) {
	if err := uiFallbackError(state); err != nil {
		return "", err
	}
	resp, err := t.bridge.request(ctx, channelOf(state), sessionIDOf(state), targetIDOf(state), &UIRequestData{
		Op:   uiOpScreenshot,
		Mode: string(modeOf(state)),
	})
	if err != nil {
		return "", err
	}
	if resp == nil || !resp.OK {
		reason := "界面截图失败"
		if resp != nil && resp.Error != "" {
			reason = resp.Error
		}
		return "", errors.New(reason)
	}
	if resp.Screenshot == nil || resp.Screenshot.FileID == "" {
		return "", errors.New("页面没有返回截图文件")
	}

	// 截图由执行器浏览器上传到文件服务，这里按上传者归属取回宿主机路径再转发
	path, name, ok := t.bridge.fileOf(ownerOf(state), resp.Screenshot.FileID)
	if !ok {
		return "", errors.New("截图文件已失效，请重新截图")
	}
	mediaMeta := messages.NewMediaMetaData()
	if name != "" {
		mediaMeta.SetFileName(name)
	}
	if caption, _ := params["caption"].(string); caption != "" {
		mediaMeta.SetValue("caption", caption)
	}
	if _, err := sendFileToUser(ctx, t.bridge.messageBus(), state, messages.Media{
		Type:     messages.MediaTypeImage,
		URL:      path,
		Metadata: mediaMeta,
	}); err != nil {
		return "", err
	}
	return "已把当前界面截图发给用户。", nil
}

// ownerOf 取当前会话的用户标识：文件服务按上传者归属校验文件。
func ownerOf(state *common.AgentMessage) string {
	if state == nil || state.Input == nil || state.Input.Sender == nil {
		return ""
	}
	return state.Input.Sender.AccountID
}
