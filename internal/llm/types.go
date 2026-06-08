// Package llm 是 LLM 客户端 + SSE 解析（对标 Python core/llm_client.py）。
//
// 面向 Anthropic Messages 协议兼容的第三方网关；流式累积与非流式 JSON
// 反序列化都产出等价的 *Message（含 Content[] + StopReason）。
package llm

// Message 是一次 LLM 调用的归一化结果。
//
// 非流式：HTTP 响应体直接 json.Unmarshal 成 Message；
// 流式：SSE 累积后手动构造 Message。两者结构等价（方案 §4.2 契约 3）。
type Message struct {
	Type       string         `json:"type"`
	Role       string         `json:"role"`
	Content    []ContentBlock `json:"content"`
	StopReason string         `json:"stop_reason"`
	ID         string         `json:"id,omitempty"`
	Model      string         `json:"model,omitempty"`
	Usage      *Usage         `json:"usage,omitempty"`
}

// ContentBlock 是一个内容块：type=text 或 type=tool_use。
type ContentBlock struct {
	Type  string                 `json:"type"`
	Text  string                 `json:"text,omitempty"`  // type=text
	ID    string                 `json:"id,omitempty"`    // type=tool_use
	Name  string                 `json:"name,omitempty"`  // type=tool_use
	Input map[string]interface{} `json:"input,omitempty"` // type=tool_use
}

// Usage 是 token 用量统计。
type Usage struct {
	InputTokens  int `json:"input_tokens"`
	OutputTokens int `json:"output_tokens"`
}
