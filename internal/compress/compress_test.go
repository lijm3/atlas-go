package compress

import (
	"fmt"
	"strings"
	"testing"
)

func mkToolResultMsg(id, content string) map[string]interface{} {
	return map[string]interface{}{
		"role": "user",
		"content": []interface{}{
			map[string]interface{}{"type": "tool_result", "tool_use_id": id, "content": content},
		},
	}
}

// trContent 取出第 i 条消息里第一个 tool_result 的 content。
func trContent(msg map[string]interface{}) interface{} {
	parts := msg["content"].([]interface{})
	return parts[0].(map[string]interface{})["content"]
}

func TestEstimateTokens(t *testing.T) {
	msgs := []map[string]interface{}{{"role": "user", "content": "hello world 你好世界"}}
	if got := EstimateTokens(msgs); got <= 0 {
		t.Errorf("应估算出正 token 数，得到 %d", got)
	}
	if EstimateTokens(nil) != 0 {
		// nil marshals to "null"(4字节)//3=1，非严格 0；仅确认不 panic
	}
}

func TestMicrocompact(t *testing.T) {
	long := strings.Repeat("x", 200)
	msgs := []map[string]interface{}{
		mkToolResultMsg("1", long),
		mkToolResultMsg("2", long),
		mkToolResultMsg("3", long),
		mkToolResultMsg("4", long),
		mkToolResultMsg("5", long),
	}
	Microcompact(msgs)
	// 前 2 个（5-3）应被清理，后 3 个保留
	if trContent(msgs[0]) != "[cleared]" || trContent(msgs[1]) != "[cleared]" {
		t.Errorf("旧 tool_result 应置 [cleared]，得到 %v / %v", trContent(msgs[0]), trContent(msgs[1]))
	}
	if trContent(msgs[2]) != long || trContent(msgs[4]) != long {
		t.Error("最近 3 个 tool_result 应保留原文")
	}
}

func TestMicrocompactShortKept(t *testing.T) {
	// 短文本（≤100 字符）即使是旧的也不清理（对齐 Python len>100 判定）
	msgs := []map[string]interface{}{
		mkToolResultMsg("1", "short"),
		mkToolResultMsg("2", "x"),
		mkToolResultMsg("3", "y"),
		mkToolResultMsg("4", "z"),
	}
	Microcompact(msgs)
	if trContent(msgs[0]) != "short" {
		t.Errorf("短文本旧 tool_result 不应清理，得到 %v", trContent(msgs[0]))
	}
}

func TestAutoCompactFallback(t *testing.T) {
	msgs := make([]map[string]interface{}, 10)
	for i := range msgs {
		msgs[i] = map[string]interface{}{"role": "user", "content": fmt.Sprintf("msg%d", i)}
	}
	out := AutoCompact(msgs, nil, t.TempDir()) // client=nil → 截断兜底
	if len(out) != 7 {                         // 1 prefix + 最后 6 条
		t.Fatalf("兜底应为 1+6=7 条，得到 %d", len(out))
	}
	prefix, _ := out[0]["content"].(string)
	if !strings.Contains(prefix, "Compressed") || !strings.Contains(prefix, "summary unavailable") {
		t.Errorf("兜底首条应含压缩提示，得到 %q", prefix)
	}
	if last, _ := out[6]["content"].(string); last != "msg9" {
		t.Errorf("末条应为 msg9，得到 %q", last)
	}
}
