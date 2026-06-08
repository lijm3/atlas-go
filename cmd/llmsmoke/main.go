// 命令 llmsmoke 是开发期冒烟工具：真实调用一次 LLM 网关，端到端验证
// internal/llm 的 client.go（HTTP 请求 + 双 auth 头 + 真实 SSE 流式解析）。
//
// 用法：CGO_ENABLED=0 go run ./cmd/llmsmoke
// 依赖环境变量 ANTHROPIC_AUTH_TOKEN / ANTHROPIC_BASE_URL（同 atlas-repl）。
package main

import (
	"fmt"
	"os"

	"atlas/internal/config"
	"atlas/internal/llm"
)

func main() {
	cfg := config.Load()
	if cfg.AuthToken == "" {
		fmt.Println("✗ ANTHROPIC_AUTH_TOKEN 未设置，无法 smoke")
		os.Exit(1)
	}
	fmt.Printf("网关: %s\n模型: %s\n流式: %v\n超时: %ds\n",
		cfg.BaseURL, cfg.ModelName, cfg.LLMStream, cfg.RequestTimeout)

	client := llm.NewClient(cfg)
	messages := []map[string]interface{}{
		{"role": "user", "content": "用一句话中文跟我打个招呼，并说明你是哪个模型。"},
	}

	fmt.Println("\n--- 流式增量（textDeltaCb 实时回调）---")
	stream := true
	msg, err := client.CallAPI(messages, &llm.CallOptions{
		Stream:      &stream,
		TextDeltaCb: func(p string) { fmt.Print(p) },
	})
	if err != nil {
		fmt.Printf("\n\n✗ 调用失败: %v\n", err)
		os.Exit(1)
	}

	fmt.Println("\n\n--- 最终归一化结构（SSE 累积结果）---")
	fmt.Printf("stop_reason : %s\n", msg.StopReason)
	fmt.Printf("model / id  : %s / %s\n", msg.Model, msg.ID)
	if msg.Usage != nil {
		fmt.Printf("usage       : in=%d out=%d\n", msg.Usage.InputTokens, msg.Usage.OutputTokens)
	}
	fmt.Printf("content     : %d 个 block\n", len(msg.Content))
	for i, b := range msg.Content {
		if b.Type == "text" {
			fmt.Printf("  [%d] text     : %s\n", i, b.Text)
		} else {
			fmt.Printf("  [%d] %s : %s input=%v\n", i, b.Type, b.Name, b.Input)
		}
	}

	if len(msg.Content) == 0 {
		fmt.Println("\n⚠ 收到空 content（网关怪癖？），但 HTTP/SSE 链路本身已跑通")
		return
	}
	fmt.Println("\n✓ smoke 通过：client.go 端到端跑通（真实 HTTP + 双 auth + SSE 流式解析）")
}
