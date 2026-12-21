package messages

import (
	"strings"
)

type MediaType string

const (
	MediaTypeImage MediaType = "image"
	MediaTypeAudio MediaType = "audio"
	MediaTypeFile  MediaType = "document"
)

// Media 媒体文件
type Media struct {
	Type     MediaType      `json:"type"`               // image, video, audio, document
	URL      string         `json:"url"`                // 文件URL
	Base64   string         `json:"base64"`             // Base64编码内容
	MimeType string         `json:"mimetype"`           // MIME类型
	Metadata *MediaMetaData `json:"metadata,omitempty"` // 额外元数据（如加密参数等）
}

// ImageMedia 把 app-server 回显的图片地址还原成前端熟悉的结构。
// data URL 拆回 base64 + mimetype，和 chat.send 上传图片的形态保持一致。
func ImageMedia(url string) Media {
	media := Media{Type: MediaTypeImage, URL: url}
	if !strings.HasPrefix(url, "data:") {
		return media
	}
	idx := strings.Index(url, ";base64,")
	if idx <= len("data:") {
		return media
	}
	media.MimeType = url[len("data:"):idx]
	media.Base64 = url[idx+len(";base64,"):]
	media.URL = ""
	return media
}
