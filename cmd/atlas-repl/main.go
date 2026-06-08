// 命令 atlas-repl 是 atlas 的命令行 REPL 入口（对标 Python 版 main.py）。
//
// P0 阶段仅作脚手架：打印版本与已加载配置，用于验证
//   ① 模块 import 链通畅（cmd → internal/config）；
//   ② CGO_ENABLED=0 能静态编译出无外部 DLL 依赖的单 exe（方案 §5.4 防闪退硬指标）。
// REPL 主循环、LLM 客户端、四道闸门等在后续 Phase 接入。
package main

import (
	"fmt"
	"runtime"

	"atlas/internal/config"
)

// version 由后续构建经 -ldflags "-X main.version=..." 注入；P0 暂用占位值。
var version = "0.0.0-dev"

func main() {
	cfg := config.Load()

	fmt.Println("atlas-go (Go 全量迁移 · P0 脚手架)")
	fmt.Printf("  版本      : %s\n", version)
	fmt.Printf("  Go 运行时 : %s %s/%s\n", runtime.Version(), runtime.GOOS, runtime.GOARCH)
	fmt.Println("  ---- 配置（来自环境变量 / 默认值）----")
	fmt.Printf("  BaseURL              : %s\n", cfg.BaseURL)
	fmt.Printf("  ModelName            : %s\n", cfg.ModelName)
	fmt.Printf("  LLMStream            : %v\n", cfg.LLMStream)
	fmt.Printf("  MaxAgentRounds       : %d\n", cfg.MaxAgentRounds)
	fmt.Printf("  MaxToolCalls         : %d\n", cfg.MaxToolCalls)
	fmt.Printf("  MaxToolCallsPerRound : %d\n", cfg.MaxToolCallsPerRound)
	fmt.Printf("  WallClockTimeout     : %ds\n", cfg.WallClockTimeout)
	fmt.Printf("  TokenBudget          : %d\n", cfg.TokenBudget)
	fmt.Printf("  TokenThreshold       : %d\n", cfg.TokenThreshold)
	fmt.Printf("  WorkDir              : %s\n", cfg.WorkDir)

	if cfg.AuthToken == "" {
		fmt.Println("  ⚠ ANTHROPIC_AUTH_TOKEN 未设置（后续 LLM 调用需要）")
	} else {
		fmt.Println("  ANTHROPIC_AUTH_TOKEN : 已设置")
	}
}
