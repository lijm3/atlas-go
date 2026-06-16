package agent

import "testing"

// TestEffectiveSystemPrompt 覆盖 workspace 覆盖的 system prompt 重渲染分支
// （对齐 Python _effective_system_prompt）：保证桌面壳路径走渲染器、REPL 路径不受影响。
func TestEffectiveSystemPrompt(t *testing.T) {
	const base = "BASE_PROMPT"
	a := NewMainAgent(nil, nil, base, nil, nil, "", nil, nil)

	// 1) 无渲染器、无覆盖 → 固定 prompt（REPL 默认路径）
	if got := a.effectiveSystemPrompt(); got != base {
		t.Fatalf("无覆盖应返回固定 prompt，得到 %q", got)
	}

	// 2) 有渲染器但无 workspace 覆盖 → 仍固定
	a.SystemPromptFor = func(ws string) string { return "WS:" + ws }
	if got := a.effectiveSystemPrompt(); got != base {
		t.Fatalf("无 workspace 覆盖应返回固定 prompt，得到 %q", got)
	}

	// 3) 有渲染器 + workspace 覆盖 → 走渲染器
	a.SessionOverrides = map[string]interface{}{"workspace": "/tmp/x"}
	if got := a.effectiveSystemPrompt(); got != "WS:/tmp/x" {
		t.Fatalf("应走渲染器，得到 %q", got)
	}

	// 4) workspace 为空串 → 回退固定（不把空 workdir 渲进 prompt）
	a.SessionOverrides["workspace"] = ""
	if got := a.effectiveSystemPrompt(); got != base {
		t.Fatalf("空 workspace 应回退固定 prompt，得到 %q", got)
	}

	// 5) 渲染器为 nil 但有覆盖 → 回退固定（REPL 即便误设 overrides 也安全）
	a.SystemPromptFor = nil
	a.SessionOverrides["workspace"] = "/tmp/y"
	if got := a.effectiveSystemPrompt(); got != base {
		t.Fatalf("无渲染器应回退固定 prompt，得到 %q", got)
	}
}
