package llm

import (
	"bufio"
	"encoding/json"
	"io"
	"sort"
	"strings"
)

// sseState 是 SSE 累积过程中的内部状态（对应 Python _consume_stream 的 state dict）。
type sseState struct {
	blocks     map[int]*blockAccum
	stopReason string
	id         string
	model      string
	usage      *Usage
}

// blockAccum 是单个 content block 的累积器（含 tool_use 的 JSON 分片缓冲 jsonBuf）。
type blockAccum struct {
	typ     string
	text    string
	id      string
	name    string
	input   map[string]interface{}
	jsonBuf string
}

func (b *blockAccum) toBlock() ContentBlock {
	cb := ContentBlock{Type: b.typ}
	switch b.typ {
	case "text":
		cb.Text = b.text
	case "tool_use":
		cb.ID = b.id
		cb.Name = b.name
		if b.input != nil {
			cb.Input = b.input
		} else {
			cb.Input = map[string]interface{}{}
		}
	}
	return cb
}

// ConsumeStream 读取 Anthropic Messages SSE 字节流并累积成与非流式等价的 *Message。
//
// 复刻 Python _consume_stream：
//   - 按字节读行（\n 是 ASCII，不会切坏 UTF-8 多字节序列），整行再转 string；
//   - 只处理 "data:" 行，遇 "[DONE]" 结束，坏 JSON 行跳过；
//   - textDeltaCb 每次收到 text_delta 片段时回调（可为 nil），回调内 panic 被吞掉。
func ConsumeStream(r io.Reader, textDeltaCb func(string)) (*Message, error) {
	state := &sseState{
		blocks:     map[int]*blockAccum{},
		stopReason: "end_turn",
	}
	br := bufio.NewReader(r)
	for {
		lineBytes, err := br.ReadBytes('\n')
		if len(lineBytes) > 0 {
			line := strings.TrimRight(string(lineBytes), "\r\n")
			if line != "" && strings.HasPrefix(line, "data:") {
				raw := strings.TrimSpace(line[len("data:"):])
				if raw == "[DONE]" {
					break
				}
				var data map[string]interface{}
				if json.Unmarshal([]byte(raw), &data) == nil {
					parseSSEEvent(data, state, textDeltaCb)
				}
			}
		}
		if err != nil {
			break // EOF 或读取错误，结束累积
		}
	}

	// 按 index 排序输出 content（对应 Python sorted(state["blocks"].items())）。
	idxs := make([]int, 0, len(state.blocks))
	for i := range state.blocks {
		idxs = append(idxs, i)
	}
	sort.Ints(idxs)
	content := make([]ContentBlock, 0, len(idxs))
	for _, i := range idxs {
		content = append(content, state.blocks[i].toBlock())
	}

	return &Message{
		Type:       "message",
		Role:       "assistant",
		Content:    content,
		StopReason: orDefault(state.stopReason, "end_turn"),
		ID:         state.id,
		Model:      state.model,
		Usage:      state.usage,
	}, nil
}

// parseSSEEvent 累积单个 Anthropic Messages SSE 事件，更新 state（对应 Python _parse_sse_event）。
func parseSSEEvent(data map[string]interface{}, state *sseState, textDeltaCb func(string)) {
	et, _ := data["type"].(string)
	switch et {
	case "content_block_start":
		idx := toInt(data["index"])
		cb, _ := data["content_block"].(map[string]interface{})
		cbt, _ := cb["type"].(string)
		switch cbt {
		case "text":
			text, _ := cb["text"].(string)
			state.blocks[idx] = &blockAccum{typ: "text", text: text}
		case "tool_use":
			id, _ := cb["id"].(string)
			name, _ := cb["name"].(string)
			input, _ := cb["input"].(map[string]interface{})
			state.blocks[idx] = &blockAccum{typ: "tool_use", id: id, name: name, input: input}
		}
	case "content_block_delta":
		idx := toInt(data["index"])
		delta, _ := data["delta"].(map[string]interface{})
		dt, _ := delta["type"].(string)
		block := state.blocks[idx]
		if block == nil {
			return
		}
		if dt == "text_delta" && block.typ == "text" {
			piece, _ := delta["text"].(string)
			block.text += piece
			if piece != "" && textDeltaCb != nil {
				safeCallback(textDeltaCb, piece)
			}
		} else if dt == "input_json_delta" && block.typ == "tool_use" {
			pj, _ := delta["partial_json"].(string)
			block.jsonBuf += pj
		}
	case "content_block_stop":
		idx := toInt(data["index"])
		block := state.blocks[idx]
		if block != nil && block.typ == "tool_use" {
			if block.jsonBuf != "" {
				block.input = mergePartialJSON(block.jsonBuf)
			}
			block.jsonBuf = ""
		}
	case "message_delta":
		md, _ := data["delta"].(map[string]interface{})
		if sr, ok := md["stop_reason"].(string); ok {
			state.stopReason = sr
		}
		if u, ok := md["usage"].(map[string]interface{}); ok {
			state.usage = parseUsage(u)
		}
	case "message_start":
		msg, _ := data["message"].(map[string]interface{})
		if id, ok := msg["id"].(string); ok && id != "" {
			state.id = id
		}
		if m, ok := msg["model"].(string); ok && m != "" {
			state.model = m
		}
	}
}

// safeCallback 调用 text_delta 回调并吞掉其 panic（对应 Python try/except pass）。
func safeCallback(cb func(string), piece string) {
	defer func() { _ = recover() }()
	cb(piece)
}

// mergePartialJSON 把累积的 partial_json 缓冲解析为 map；空或非法返回空 map
// （对应 Python _merge_partial_json）。
func mergePartialJSON(buf string) map[string]interface{} {
	if strings.TrimSpace(buf) == "" {
		return map[string]interface{}{}
	}
	var m map[string]interface{}
	if json.Unmarshal([]byte(buf), &m) != nil {
		return map[string]interface{}{}
	}
	return m
}

func parseUsage(u map[string]interface{}) *Usage {
	return &Usage{
		InputTokens:  toInt(u["input_tokens"]),
		OutputTokens: toInt(u["output_tokens"]),
	}
}

// toInt 把 JSON 数字（反序列化后是 float64）转 int。
func toInt(v interface{}) int {
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	case json.Number:
		i, _ := n.Int64()
		return int(i)
	}
	return 0
}

func orDefault(s, def string) string {
	if s == "" {
		return def
	}
	return s
}
