package sdk

import (
	"context"
	"crypto/md5"
	"encoding/base64"
	"fmt"
	"time"

	"github.com/kinwyb/buibuiCodex/internal/common/messages"
)

// 媒体文件处理

// SendMedia 主动发送媒体资源
func (m *WsManager) SendMedia(ctx context.Context, mediaType string, reqID string, chatID string, mediaID string) error {
	if !m.IsConnected() {
		return ErrNotConnected
	}
	cmd := WsCmdSendMsg
	if reqID != "" {
		cmd = WsCmdResponse
	} else {
		reqID = generateReqID(WsCmdSendMsg)
	}
	body := map[string]any{
		"chatid":  chatID,
		"msgtype": mediaType,
		mediaType: map[string]any{
			"media_id": mediaID,
		},
	}
	_, err := m.SendReply(ctx, reqID, body, cmd)
	return err
}

// DownloadFile 下载并解密文件
// url: 文件下载地址
// aesKey: Base64编码的AES密钥 (来自消息中的 aeskey)
// 返回: 解密后的文件数据, 文件名, 错误
func (m *WsManager) DownloadFile(ctx context.Context, fileURL, aesKey string) ([]byte, string, error) {
	if !m.IsConnected() {
		return nil, "", ErrNotConnected
	}

	timeout := time.Duration(m.config.RequestTimeout) * time.Millisecond
	downloader := newFileDownloader(timeout)

	return downloader.DownloadFile(ctx, fileURL, aesKey)
}

// DownloadImage 下载并解密图片
// 从 bus.Media 中获取 URL 和 aeskey
func (m *WsManager) DownloadImage(ctx context.Context, media *messages.Media) ([]byte, string, error) {
	if media == nil || media.URL == "" {
		return nil, "", fmt.Errorf("media URL is empty")
	}

	aesKey := ""
	if media.Metadata != nil {
		aesKey = media.Metadata.AesKey()
	}

	return m.DownloadFile(ctx, media.URL, aesKey)
}

// UploadMedia 上传临时素材到企业微信
// mediaType: "file" / "image" / "voice" / "video"
// 返回: media_id（3天内有效），错误
func (m *WsManager) UploadMedia(ctx context.Context, mediaType, filename string, data []byte) (string, error) {
	if !m.IsConnected() {
		return "", ErrNotConnected
	}

	totalSize := len(data)
	if totalSize < 5 {
		return "", fmt.Errorf("file too small: %d bytes, minimum 5", totalSize)
	}

	// 分片大小 512KB，最多 100 分片
	const chunkSize = 512 * 1024
	totalChunks := (totalSize + chunkSize - 1) / chunkSize
	if totalChunks > 100 {
		return "", fmt.Errorf("file too large: %d chunks, maximum 100", totalChunks)
	}

	// 计算 MD5
	md5 := fmt.Sprintf("%x", computeMD5(data))

	var mediaID string
	var lastErr error

	// 最多重试 3 次（上传会话 30 分钟有效，分片幂等可重复上传）
	for attempt := 1; attempt <= 3; attempt++ {
		if attempt > 1 {
			// 断线后重连，等连接稳定再重试
			time.Sleep(2 * time.Second)
			if !m.IsConnected() {
				return "", fmt.Errorf("connection lost, upload aborted: %w", lastErr)
			}
		}

		// 1. 初始化上传
		uploadID, err := m.uploadMediaInit(ctx, mediaType, filename, totalSize, totalChunks, md5)
		if err != nil {
			lastErr = fmt.Errorf("upload init failed: %w", err)
			if attempt < 3 {
				m.logger.Warn("Upload init failed, will retry", "attempt", attempt, "error", err)
				continue
			}
			return "", lastErr
		}

		// 2. 分片上传
		uploadFailed := false
		for i := range totalChunks {
			start := i * chunkSize
			end := start + chunkSize
			if end > totalSize {
				end = totalSize
			}
			chunkData := data[start:end]
			if err := m.uploadMediaChunk(ctx, uploadID, i, chunkData); err != nil {
				lastErr = fmt.Errorf("upload chunk %d failed: %w", i, err)
				if attempt < 3 {
					m.logger.Warn("Upload chunk failed, will retry from init", "attempt", attempt, "chunk", i, "error", err)
				}
				uploadFailed = true
				break
			}
		}
		if uploadFailed {
			continue
		}

		// 3. 完成上传
		mediaID, err = m.uploadMediaFinish(ctx, uploadID)
		if err != nil {
			lastErr = fmt.Errorf("upload finish failed: %w", err)
			if attempt < 3 {
				m.logger.Warn("Upload finish failed, will retry", "attempt", attempt, "error", err)
				continue
			}
			return "", lastErr
		}

		return mediaID, nil
	}

	return "", lastErr
}

// uploadMediaInit 上传初始化
func (m *WsManager) uploadMediaInit(ctx context.Context, mediaType, filename string, totalSize, totalChunks int, md5 string) (string, error) {
	body := map[string]any{
		"type":         mediaType,
		"filename":     filename,
		"total_size":   totalSize,
		"total_chunks": totalChunks,
		"md5":          md5,
	}

	frame, err := m.SendCommand(ctx, WsCmdUploadMediaInit, body, 30*time.Second)
	if err != nil {
		return "", err
	}

	if frame.ErrCode != 0 {
		return "", fmt.Errorf("upload init error: %d %s", frame.ErrCode, frame.ErrMsg)
	}

	if uploadID, ok := getStringFromMap(frame.Body, "upload_id"); ok {
		return uploadID, nil
	}
	return "", fmt.Errorf("upload_id not found in response")
}

// uploadMediaChunk 上传分片
func (m *WsManager) uploadMediaChunk(ctx context.Context, uploadID string, chunkIndex int, data []byte) error {
	body := map[string]any{
		"upload_id":   uploadID,
		"chunk_index": chunkIndex,
		"base64_data": base64.StdEncoding.EncodeToString(data),
	}

	frame, err := m.SendCommand(ctx, WsCmdUploadMediaChunk, body, 30*time.Second)
	if err != nil {
		return err
	}

	if frame.ErrCode != 0 {
		return fmt.Errorf("upload chunk %d error: %d %s", chunkIndex, frame.ErrCode, frame.ErrMsg)
	}

	return nil
}

// uploadMediaFinish 完成上传
func (m *WsManager) uploadMediaFinish(ctx context.Context, uploadID string) (string, error) {
	body := map[string]any{
		"upload_id": uploadID,
	}

	frame, err := m.SendCommand(ctx, WsCmdUploadMediaFinish, body, 30*time.Second)
	if err != nil {
		return "", err
	}

	if frame.ErrCode != 0 {
		return "", fmt.Errorf("upload finish error: %d %s", frame.ErrCode, frame.ErrMsg)
	}

	if mediaID, ok := getStringFromMap(frame.Body, "media_id"); ok {
		return mediaID, nil
	}
	return "", fmt.Errorf("media_id not found in response")
}

// ProcessMedia 下载并解密媒体文件，填充 Media 字段
func (m *WsManager) ProcessMedia(ctx context.Context, inbound *messages.InputMessage) {
	// 倒序遍历以支持安全删除 document 项
	for i := len(inbound.Media) - 1; i >= 0; i-- {
		media := &inbound.Media[i]
		switch media.Type {
		case messages.MediaTypeImage, messages.MediaTypeAudio:
			data, filename, err := m.DownloadImage(ctx, media)
			if err != nil {
				m.logger.Warn("Failed to download media", "type", media.Type, "error", err)
				continue
			}
			media.Base64 = base64.StdEncoding.EncodeToString(data)
			media.URL = "" // 清空 URL，避免 OpenAI 接口优先使用已失效的临时链接
			media.MimeType = detectMimeType(data)
			if media.Metadata == nil {
				media.Metadata = messages.NewMediaMetaData()
			}
			media.Metadata.SetFileName(filename)

		case messages.MediaTypeFile:
			aesKey := ""
			if media.Metadata != nil {
				aesKey = media.Metadata.AesKey()
			}
			data, filename, err := m.DownloadFile(ctx, media.URL, aesKey)
			if err != nil {
				m.logger.Warn("Failed to download document", "error", err)
				continue
			}
			tmpPathName := aesKey
			filePath, ext := m.fs.Write(tmpPathName, filename, data)
			media.URL = filePath
			media.MimeType = ext
			media.Metadata.SetFileName(filename)
		}
	}
}

// computeMD5 计算数据的 MD5 值
func computeMD5(data []byte) []byte {
	h := md5.New()
	h.Write(data)
	return h.Sum(nil)
}

// getStringFromMap 从 map 中获取字符串值
func getStringFromMap(m map[string]any, key string) (string, bool) {
	if m == nil {
		return "", false
	}
	v, ok := m[key]
	if !ok {
		return "", false
	}
	if s, ok := v.(string); ok {
		return s, true
	}
	return "", false
}
