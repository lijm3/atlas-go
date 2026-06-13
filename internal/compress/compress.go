// Package compress 是上下文压缩（对标 Python utils/compression.py）：
//   - EstimateTokens：token 估算（本轮纯文本字节//3 回退路径）
//   - Microcompact：把除最近 3 个外的旧 tool_result 置 [cleared]（原地）
//   - AutoCompact：transcript 落盘 + LLM 摘要 + 失败截断兜底
package compress

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"atlas/internal/hook"
	"atlas/internal/llm"
)

// EstimateTokens 估算消息列表的 token 数。
//
// 本轮简化：UTF-8 字节数 // 3（对标 Python 未装 tiktoken 时的回退路径）。
// 与「装了 tiktoken 的 Python」或「含图像的历史」有偏差，仅影响 auto_compact 触发
// 时机（方案允许放宽 §4.3）；后续补 image_utils 时再加图像 token 补偿。
func EstimateTokens(messages []map[string]interface{}) int {
	b, err := json.Marshal(messages)
	if err != nil {
		return 0
	}
	return len(b) / 3
}

// Microcompact 微压缩（原地修改 messages）：把除最近 3 个之外的旧 tool_result 的
// 文本 content 置为 "[cleared]"（对标 Python microcompact 的 tool_result 清理部分）。
//
// 本轮只做 tool_result 文本清理；image block 清理待 image_utils 迁移后补（TODO）。
func Microcompact(messages []map[string]interface{}) {
	var toolResults []map[string]interface{}
	for _, msg := range messages {
		if msg["role"] != "user" {
			continue
		}
		content, ok := msg["content"].([]interface{})
		if !ok {
			continue
		}
		for _, part := range content {
			if pm, ok := part.(map[string]interface{}); ok && pm["type"] == "tool_result" {
				toolResults = append(toolResults, pm)
			}
		}
	}
	if len(toolResults) <= 3 {
		return
	}
	for _, part := range toolResults[:len(toolResults)-3] {
		switch c := part["content"].(type) {
		case string:
			if len([]rune(c)) > 100 { // 对齐 Python len(content) > 100（字符数）
				part["content"] = "[cleared]"
			}
		case []interface{}:
			// content 为 block 列表（如 read_image 输出）：本轮简化为占位串
			part["content"] = "[cleared]"
		}
	}
}

// AutoCompact 自动压缩：保存完整 transcript 到 transcriptDir，再让 LLM 生成摘要。
// 任一环节失败都不向上抛（压缩是恢复机制，不能成为新故障源）：
//   - transcript 落盘失败 → 仅置空路径，继续摘要
//   - LLM 摘要失败/空 → 截断兜底（保留最后 6 条原文）
//
// 对标 Python utils/compression.auto_compact。client 为 nil 时直接走截断兜底。
// Summarizer 抽象 AutoCompact 的 LLM 调用（*llm.Client 与 agent 包的 mock 都满足）。
type Summarizer interface {
	CallAPI(messages []map[string]interface{}, opts *llm.CallOptions) (*llm.Message, error)
}

func AutoCompact(messages []map[string]interface{}, client Summarizer, transcriptDir string) []map[string]interface{} {
	// PreCompact 钩子：在落盘和摘要之前触发，给外部审计 / 落盘一次机会（对齐 Python）。
	hook.FireHook(hook.PreCompact, hook.HookContext{
		AgentRole: "lead", MessageCount: len(messages), TokenEstimate: EstimateTokens(messages),
	})

	// 1) 保存完整 transcript（失败不影响压缩）
	transcriptPath := ""
	if err := os.MkdirAll(transcriptDir, 0o755); err == nil {
		p := filepath.Join(transcriptDir, fmt.Sprintf("transcript_%d.jsonl", time.Now().Unix()))
		if f, err := os.Create(p); err == nil {
			for _, msg := range messages {
				if line, err := json.Marshal(msg); err == nil {
					f.Write(line)
					f.Write([]byte("\n"))
				}
			}
			f.Close()
			transcriptPath = p
		}
	}

	// 2) 提取最近对话文本（截断到最后 80000 字符，rune 安全）
	convBytes, _ := json.Marshal(messages)
	conv := []rune(string(convBytes))
	if len(conv) > 80000 {
		conv = conv[len(conv)-80000:]
	}
	convText := string(conv)

	// 3) LLM 摘要（失败走兜底）
	summary := ""
	if client != nil {
		resp, err := client.CallAPI(
			[]map[string]interface{}{{"role": "user", "content": "Summarize for continuity:\n" + convText}},
			&llm.CallOptions{MaxTokens: 2000},
		)
		if err == nil && resp != nil {
			var sb strings.Builder
			for _, block := range resp.Content {
				if block.Type == "text" {
					sb.WriteString(block.Text)
				}
			}
			summary = strings.TrimSpace(sb.String())
		}
	}

	if summary == "" {
		// 截断兜底：保留最后 6 条原文，保证对话能继续
		tail := messages
		if len(messages) > 6 {
			tail = messages[len(messages)-6:]
		}
		prefix := map[string]interface{}{
			"role": "user",
			"content": fmt.Sprintf("[Compressed. Transcript: %s]\n(summary unavailable, kept last %d messages)",
				transcriptPath, len(tail)),
		}
		return append([]map[string]interface{}{prefix}, tail...)
	}

	return []map[string]interface{}{
		{"role": "user", "content": fmt.Sprintf("[Compressed. Transcript: %s]\n%s", transcriptPath, summary)},
	}
}
