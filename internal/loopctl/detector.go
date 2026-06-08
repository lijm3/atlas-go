package loopctl

import (
	"crypto/md5"
	"encoding/hex"
	"strings"
)

// ignoredKeys 是指纹规范化时忽略的噪声字段（避免随机字段影响指纹）。
var ignoredKeys = map[string]bool{"timestamp": true, "ts": true, "time": true, "nonce": true}

type fpEntry struct {
	name string
	fp   string
}

// LoopDetector 检测重复工具调用（含简单的 ABAB 模式循环）。
type LoopDetector struct {
	WindowSize  int
	Threshold   int
	callHistory []fpEntry // 上限 WindowSize*4（对应 Python deque(maxlen=window*4)）
}

// NewLoopDetector 默认 window_size=3, threshold=2（与 Python 一致）。
func NewLoopDetector(windowSize, threshold int) *LoopDetector {
	return &LoopDetector{WindowSize: windowSize, Threshold: threshold}
}

// normalizeInput 过滤噪声字段并 strip 字符串值（仅顶层，对应 Python 实现）。
func (d *LoopDetector) normalizeInput(input map[string]interface{}) map[string]interface{} {
	cleaned := make(map[string]interface{}, len(input))
	for k, v := range input {
		if ignoredKeys[k] {
			continue
		}
		if s, ok := v.(string); ok {
			cleaned[k] = strings.TrimSpace(s)
		} else {
			cleaned[k] = v
		}
	}
	return cleaned
}

// Fingerprint 为工具调用生成稳定短指纹：md5("name:"+json)[:16]。
// json 经 PyDumps 与 Python json.dumps(sort_keys=True,ensure_ascii=False) 字节一致。
func (d *LoopDetector) Fingerprint(toolName string, input map[string]interface{}) string {
	normalized := d.normalizeInput(input)
	raw := toolName + ":" + PyDumps(normalized)
	sum := md5.Sum([]byte(raw))
	return hex.EncodeToString(sum[:])[:16]
}

// AddCall 记录调用并检查循环。返回 true 表示检测到高概率循环。
func (d *LoopDetector) AddCall(toolName string, input map[string]interface{}) bool {
	fp := d.Fingerprint(toolName, input)
	d.callHistory = append(d.callHistory, fpEntry{name: toolName, fp: fp})
	if maxLen := d.WindowSize * 4; len(d.callHistory) > maxLen {
		d.callHistory = d.callHistory[len(d.callHistory)-maxLen:]
	}

	// recent = 最后 WindowSize 个（对应 Python list(history)[-window:]）
	recent := d.callHistory
	if len(recent) > d.WindowSize {
		recent = recent[len(recent)-d.WindowSize:]
	}

	repeated := 0
	for _, e := range recent {
		if e.fp == fp {
			repeated++
		}
	}
	if repeated >= d.Threshold {
		return true
	}

	// ABAB 之类的交替模式：仅当 recent 至少 4 个（即 WindowSize>=4）时才可能成立。
	if len(recent) >= 4 {
		n := len(recent)
		if recent[n-4].name == recent[n-2].name && recent[n-3].name == recent[n-1].name {
			return true
		}
	}
	return false
}
