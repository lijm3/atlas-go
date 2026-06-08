// SSE 解析对拍测试：用手写的代表性 SSE 流（中文累加 / tool_use 分片合并 /
// 噪声 event: 行 / 坏 JSON 行 / 多 block 排序）验证 Go ConsumeStream 与 Python
// core/llm_client._consume_stream 行为一致。
//
//   - fixtureSSE：与 Python 探针生成的 SSE 字节流语义一致；
//   - wantCanonical：Python 真实 _consume_stream 输出的
//     json.dumps(out, sort_keys=True, ensure_ascii=False) 基准。
package llm

import (
	"encoding/json"
	"strings"
	"testing"

	"atlas/internal/loopctl"
)

const fixtureSSE = `event: message_start
data: {"type": "message_start", "message": {"id": "msg_01", "model": "gpt-5.4"}}
data: {"type": "content_block_start", "index": 0, "content_block": {"type": "text", "text": ""}}
data: {"type": "content_block_delta", "index": 0, "delta": {"type": "text_delta", "text": "我来查"}}
data: {"type": "content_block_delta", "index": 0, "delta": {"type": "text_delta", "text": "一下 wd"}}
data: {"type": "content_block_stop", "index": 0}
data: BADJSON_SHOULD_SKIP

data: {"type": "content_block_start", "index": 1, "content_block": {"type": "tool_use", "id": "toolu_1", "name": "bash", "input": {}}}
data: {"type": "content_block_delta", "index": 1, "delta": {"type": "input_json_delta", "partial_json": "{\"comm"}}
data: {"type": "content_block_delta", "index": 1, "delta": {"type": "input_json_delta", "partial_json": "and\": \"ls -la\"}"}}
data: {"type": "content_block_stop", "index": 1}
data: {"type": "message_delta", "delta": {"stop_reason": "tool_use", "usage": {"input_tokens": 12, "output_tokens": 34}}}
data: [DONE]`

const wantCanonical = `{"content": [{"text": "我来查一下 wd", "type": "text"}, {"id": "toolu_1", "input": {"command": "ls -la"}, "name": "bash", "type": "tool_use"}], "id": "msg_01", "model": "gpt-5.4", "role": "assistant", "stop_reason": "tool_use", "type": "message", "usage": {"input_tokens": 12, "output_tokens": 34}}`

func messageToMap(t *testing.T, m *Message) map[string]interface{} {
	t.Helper()
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatalf("marshal Message 失败: %v", err)
	}
	var mp map[string]interface{}
	if err := json.Unmarshal(b, &mp); err != nil {
		t.Fatalf("unmarshal 成 map 失败: %v", err)
	}
	return mp
}

func TestConsumeStreamGolden(t *testing.T) {
	msg, err := ConsumeStream(strings.NewReader(fixtureSSE), nil)
	if err != nil {
		t.Fatalf("ConsumeStream 出错: %v", err)
	}

	// --- 逐字段断言 ---
	if len(msg.Content) != 2 {
		t.Fatalf("期望 2 个 content block，得到 %d", len(msg.Content))
	}
	if msg.Content[0].Type != "text" || msg.Content[0].Text != "我来查一下 wd" {
		t.Errorf("text block 不符（多段 text_delta 累加）: %+v", msg.Content[0])
	}
	tb := msg.Content[1]
	if tb.Type != "tool_use" || tb.ID != "toolu_1" || tb.Name != "bash" {
		t.Errorf("tool_use block 元信息不符: %+v", tb)
	}
	if cmd, _ := tb.Input["command"].(string); cmd != "ls -la" {
		t.Errorf("tool_use input.command 期望 'ls -la'（两段 input_json_delta 合并），得到 %v", tb.Input["command"])
	}
	if msg.StopReason != "tool_use" {
		t.Errorf("stop_reason 期望 tool_use，得到 %q", msg.StopReason)
	}
	if msg.ID != "msg_01" || msg.Model != "gpt-5.4" {
		t.Errorf("id/model 不符: id=%q model=%q", msg.ID, msg.Model)
	}
	if msg.Usage == nil || msg.Usage.InputTokens != 12 || msg.Usage.OutputTokens != 34 {
		t.Errorf("usage 不符: %+v", msg.Usage)
	}

	// --- canonical 字节级对拍（与 Python json.dumps 输出逐字符一致）---
	if got := loopctl.PyDumps(messageToMap(t, msg)); got != wantCanonical {
		t.Errorf("canonical 与 Python 基准不一致:\n  得到 %s\n  期望 %s", got, wantCanonical)
	}
}

func TestConsumeStreamTextCallback(t *testing.T) {
	var sb strings.Builder
	if _, err := ConsumeStream(strings.NewReader(fixtureSSE), func(p string) { sb.WriteString(p) }); err != nil {
		t.Fatalf("ConsumeStream 出错: %v", err)
	}
	if sb.String() != "我来查一下 wd" {
		t.Errorf("text_delta 回调累计期望 '我来查一下 wd'，得到 %q", sb.String())
	}
}

func TestConsumeStreamCallbackPanicSwallowed(t *testing.T) {
	// 回调内 panic 必须被吞掉，不影响解析（对应 Python try/except pass）。
	msg, err := ConsumeStream(strings.NewReader(fixtureSSE), func(p string) { panic("boom") })
	if err != nil {
		t.Fatalf("回调 panic 不应导致 error: %v", err)
	}
	if len(msg.Content) != 2 {
		t.Errorf("回调 panic 后仍应完整解析出 2 block，得到 %d", len(msg.Content))
	}
}
