package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"atlas/internal/config"
	"atlas/internal/hook"
)

// Client 是 LLM 客户端（对标 Python core/llm_client.py 的 LLMClient）。
// 面向 Anthropic Messages 协议兼容的第三方网关。
type Client struct {
	BaseURL     string
	AuthToken   string
	Model       string
	MaxTokens   int
	Timeout     time.Duration
	UseStream   bool
	StreamPrint bool
	httpClient  *http.Client
}

// NewClient 从配置构造客户端。
func NewClient(cfg *config.Config) *Client {
	return &Client{
		BaseURL:     strings.TrimRight(cfg.BaseURL, "/"),
		AuthToken:   cfg.AuthToken,
		Model:       cfg.ModelName,
		MaxTokens:   cfg.MaxTokens,
		Timeout:     time.Duration(cfg.RequestTimeout) * time.Second,
		UseStream:   cfg.LLMStream,
		StreamPrint: cfg.StreamPrint,
		httpClient:  &http.Client{},
	}
}

// headers 复刻 Python _headers：双 auth（Bearer + x-api-key 同值）+ anthropic-version。
func (c *Client) headers() map[string]string {
	return map[string]string{
		"Content-Type":      "application/json",
		"Authorization":     "Bearer " + c.AuthToken,
		"x-api-key":         c.AuthToken,
		"anthropic-version": "2023-06-01",
	}
}

// CallOptions 是单次调用的可选覆盖项。
type CallOptions struct {
	System      string                   // 可选 system prompt
	Tools       []map[string]interface{} // 可选工具 schema
	MaxTokens   int                      // 0 = 用 client 默认
	Model       string                   // "" = 用 client 默认（桌面壳 per-会话模型走这条）
	Stream      *bool                    // nil = 用 client 默认
	TextDeltaCb func(string)             // 仅流式生效，每段 text_delta 回调
}

// CallAPI 调用 LLM（Anthropic Messages 兼容）。流式与非流式都返回等价的 *Message
// （含 Content[] + StopReason）。对标 Python LLMClient.call_api。
func (c *Client) CallAPI(messages []map[string]interface{}, opts *CallOptions) (*Message, error) {
	if opts == nil {
		opts = &CallOptions{}
	}
	useStream := c.UseStream
	if opts.Stream != nil {
		useStream = *opts.Stream
	}
	model := c.Model
	if opts.Model != "" {
		model = opts.Model
	}
	maxTokens := c.MaxTokens
	if opts.MaxTokens > 0 {
		maxTokens = opts.MaxTokens
	}

	payload := map[string]interface{}{
		"model":      model,
		"messages":   messages,
		"max_tokens": maxTokens,
		"stream":     useStream,
	}
	if opts.System != "" {
		payload["system"] = opts.System
	}
	if len(opts.Tools) > 0 {
		payload["tools"] = opts.Tools
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("序列化请求体失败: %w", err)
	}

	// 非流式用整体超时；流式不设整体 deadline（避免长回答被截断），靠 [DONE]/EOF 结束。
	// TODO(P1后续): 流式补「读间隔超时」(自定义 Transport)，对齐 Python requests 的 timeout 语义。
	var ctx context.Context
	var cancel context.CancelFunc
	if useStream {
		ctx, cancel = context.WithCancel(context.Background())
	} else {
		ctx, cancel = context.WithTimeout(context.Background(), c.Timeout)
	}
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+"/v1/messages", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("构造请求失败: %w", err)
	}
	for k, v := range c.headers() {
		req.Header.Set(k, v)
	}

	// LLMRequest 钩子：每次 LLM 调用前触发（observer-only；高频，性能敏感）。
	// agent_role 固定 "lead"（共享 client 不感知调用方），对齐 Python core/llm_client.py。
	started := time.Now()
	hook.FireHook(hook.LLMRequest, hook.HookContext{
		AgentRole: "lead", LLMModel: model, MessageCount: len(messages),
	})

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("请求 LLM 失败: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, fmt.Errorf("LLM 返回 HTTP %d: %s", resp.StatusCode, string(b))
	}

	if !useStream {
		// 非流式：响应体结构与流式累积等价，直接反序列化成 Message。
		// Go 原生 UTF-8，省掉了 Python 的 _ensure_utf8_response 兜底。
		var msg Message
		if err := json.NewDecoder(resp.Body).Decode(&msg); err != nil {
			return nil, fmt.Errorf("解析非流式响应失败: %w", err)
		}
		c.fireLLMResponse(&msg, started)
		return &msg, nil
	}

	// 流式：交给 SSE 解析器累积。
	msg, err := ConsumeStream(resp.Body, opts.TextDeltaCb)
	if err != nil {
		return nil, err
	}
	c.fireLLMResponse(msg, started)
	return msg, nil
}

// fireLLMResponse 在 LLM 调用成功后触发 LLMResponse 钩子（对标 Python _fire_llm_response）。
// 仅成功路径触发；失败（HTTP 错误 / 解析失败）不触发，与 Python 一致。
func (c *Client) fireLLMResponse(msg *Message, started time.Time) {
	if msg == nil {
		return
	}
	model := msg.Model
	if model == "" {
		model = c.Model
	}
	in, out := 0, 0
	if msg.Usage != nil {
		in, out = msg.Usage.InputTokens, msg.Usage.OutputTokens
	}
	hook.FireHook(hook.LLMResponse, hook.HookContext{
		AgentRole:       "lead",
		LLMModel:        model,
		LLMStopReason:   msg.StopReason,
		LLMInputTokens:  in,
		LLMOutputTokens: out,
		LLMDurationMS:   time.Since(started).Milliseconds(),
	})
}
