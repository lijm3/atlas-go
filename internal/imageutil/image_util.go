// Package imageutil 负责把本地图片转换为 Anthropic image content block。
package imageutil

import (
	"encoding/base64"
	"fmt"
	"mime"
	"os"
	"path/filepath"
	"strings"

	"atlas/internal/pathutil"
)

const (
	MaxImageBytes = 5 * 1024 * 1024
	MinImageBytes = 100
	ImageTokenEst = 1500
)

var allowedMIMEs = map[string]bool{
	"image/png":  true,
	"image/jpeg": true,
	"image/webp": true,
	"image/gif":  true,
}

// GuessMediaType 根据扩展名猜测 MIME；不在白名单时退回 image/png。
func GuessMediaType(path string) string {
	mt := mime.TypeByExtension(strings.ToLower(filepath.Ext(path)))
	if i := strings.Index(mt, ";"); i >= 0 {
		mt = mt[:i]
	}
	if allowedMIMEs[mt] {
		return mt
	}
	return "image/png"
}

// FileToImageBlock 把工作区内图片转换为 Anthropic image content block。
func FileToImageBlock(workDir, path string) (map[string]interface{}, int64, string, error) {
	p, err := pathutil.SafePath(workDir, path)
	if err != nil {
		return nil, 0, "", err
	}
	info, err := os.Stat(p)
	if err != nil {
		return nil, 0, "", fmt.Errorf("图片不存在: %s", path)
	}
	if info.IsDir() {
		return nil, 0, "", fmt.Errorf("图片不存在: %s", path)
	}
	size := info.Size()
	if size < MinImageBytes {
		return nil, 0, "", fmt.Errorf("图片太小（%dB < %dB），网关可能拒收", size, MinImageBytes)
	}
	if size > MaxImageBytes {
		return nil, 0, "", fmt.Errorf("图片过大（%dB > %dB）", size, MaxImageBytes)
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return nil, 0, "", err
	}
	mediaType := GuessMediaType(p)
	block := map[string]interface{}{
		"type": "image",
		"source": map[string]interface{}{
			"type":       "base64",
			"media_type": mediaType,
			"data":       base64.StdEncoding.EncodeToString(data),
		},
	}
	return block, size, mediaType, nil
}

// IsImageBlock 判断 content block 是否为 image 类型。
func IsImageBlock(block interface{}) bool {
	m, ok := block.(map[string]interface{})
	return ok && m["type"] == "image"
}

// BlockShortDesc 生成压缩时使用的图片占位描述。
func BlockShortDesc(block map[string]interface{}) string {
	src, _ := block["source"].(map[string]interface{})
	mt, _ := src["media_type"].(string)
	if mt == "" {
		mt = "image/?"
	}
	data, _ := src["data"].(string)
	rawBytes := len(data) * 3 / 4
	return fmt.Sprintf("[image cleared: %s ~%dB]", mt, rawBytes)
}
