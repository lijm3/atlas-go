package hook

// 对拍 Python tests/test_hook_manager.py 的 ~30 个用例。
//
// 两层覆盖：
//   - 纯函数层（无子进程）：buildEnv 全事件 env 矩阵、applyStructuredStdout、matches、
//     信任门、FireHook 全局注册。快、断言精确。
//   - 子进程层（Go 经典 helper-process 模式）：用测试自身二进制做钩子脚本，跑真实
//     exit 0/1/2、matcher 过滤、阻断链早退、env 往返、SessionEnd 1.5s 超时。
//
// helper-process：钩子命令是 `"<本测试二进制>" -test.run=TestHelperProcess -- <mode>`。
// 子进程不带 -v，stdout 只含 helper 自己写的内容（无 "=== RUN" 噪声）；行为由 -- 后的
// mode token 决定，全是 shell 安全的单词，规避 cmd /c 的引号地狱。

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"atlas/internal/loopctl"
)

// ---------------- helper-process（被当作钩子脚本的子进程入口）----------------

// TestHelperProcess 既是普通测试（无 -- 参数时 no-op），也是被 RunHooks 拉起的钩子脚本。
func TestHelperProcess(t *testing.T) {
	mode := ""
	for i, a := range os.Args {
		if a == "--" && i+1 < len(os.Args) {
			mode = os.Args[i+1]
			break
		}
	}
	if mode == "" {
		return // 普通测试收集：不做任何事
	}
	switch mode {
	case "exit0":
		os.Exit(0)
	case "blockmsg":
		fmt.Fprint(os.Stderr, "blocked-reason")
		os.Exit(1)
	case "post_block":
		fmt.Fprint(os.Stderr, "post-blocked")
		os.Exit(1)
	case "stop_block":
		fmt.Fprint(os.Stderr, "non-blockable")
		os.Exit(1)
	case "inject2":
		fmt.Fprint(os.Stderr, "inject-msg")
		os.Exit(2)
	case "weird":
		os.Exit(99)
	case "upd_input":
		fmt.Fprint(os.Stdout, `{"updatedInput":{"command":"ls"}}`)
		os.Exit(0)
	case "add_ctx":
		fmt.Fprint(os.Stdout, `{"additionalContext":"ctx"}`)
		os.Exit(0)
	case "deny":
		fmt.Fprint(os.Stdout, `{"permissionDecision":"deny"}`)
		os.Exit(0)
	case "touch":
		_ = os.WriteFile("second_ran.txt", []byte("x"), 0o644)
		os.Exit(0)
	case "dumpenv":
		rec := map[string]string{}
		for _, kv := range os.Environ() {
			if strings.HasPrefix(kv, "HOOK_") {
				if i := strings.IndexByte(kv, '='); i >= 0 {
					rec[kv[:i]] = kv[i+1:]
				}
			}
		}
		b, _ := json.Marshal(rec)
		_ = os.WriteFile("env_"+os.Getenv("HOOK_EVENT")+".json", b, 0o644)
		os.Exit(0)
	case "slow":
		time.Sleep(3 * time.Second)
		fmt.Fprint(os.Stderr, "late-message")
		os.Exit(2)
	}
	os.Exit(0)
}

// helperHook 构造一条指向本测试二进制的钩子命令（mode 控制行为）。
// 用普通双引号包裹路径（不能用 %q——它会把 Windows 反斜杠转义成 \\，cmd 认不出）。
func helperHook(mode string) string {
	return fmt.Sprintf("\"%s\" -test.run=TestHelperProcess -- %s", os.Args[0], mode)
}

// ---------------- 测试夹具 ----------------

// trustedWorkdir 造一个受信工作区：.claude/ + .claude_trusted 标记。
func trustedWorkdir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	claude := filepath.Join(dir, ".claude")
	if err := os.MkdirAll(claude, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(claude, ".claude_trusted"), []byte(""), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

// writeHookConfig 把 hooks 配置写到 workdir/.claude/hooks.json。
// cfg 形如 {"PreToolUse": [{"command": "...", "matcher": "bash"}]}。
func writeHookConfig(t *testing.T, workdir string, cfg map[string][]map[string]string) {
	t.Helper()
	full := map[string]interface{}{"hooks": cfg}
	b, err := json.Marshal(full)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(workdir, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workdir, ".claude", "hooks.json"), b, 0o644); err != nil {
		t.Fatal(err)
	}
}

func cmdHook(command string) []map[string]string { return []map[string]string{{"command": command}} }
func readEnvDump(t *testing.T, workdir, event string) map[string]string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(workdir, "env_"+event+".json"))
	if err != nil {
		t.Fatalf("读 env dump 失败: %v", err)
	}
	var m map[string]string
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("解析 env dump 失败: %v", err)
	}
	return m
}

func wantEnv(t *testing.T, m map[string]string, key, want string) {
	t.Helper()
	if m[key] != want {
		t.Errorf("%s = %q, 期望 %q", key, m[key], want)
	}
}

// =========================================================================
// 信任门
// =========================================================================

func TestNoConfigInactive(t *testing.T) {
	mgr := NewHookManager(t.TempDir(), "", false)
	if mgr.IsActive() {
		t.Error("无配置不应 active")
	}
	r := mgr.RunHooks(PreToolUse, HookContext{ToolName: "bash"})
	if r.Blocked || len(r.Messages) != 0 {
		t.Errorf("无配置应返回空 result，得到 %+v", r)
	}
}

func TestConfigButNoTrustMarker(t *testing.T) {
	dir := t.TempDir() // 不建 .claude_trusted
	writeHookConfig(t, dir, map[string][]map[string]string{PreToolUse: cmdHook(helperHook("blockmsg"))})
	mgr := NewHookManager(dir, "", false)
	if mgr.IsActive() {
		t.Error("有配置但无信任标记不应 active")
	}
	r := mgr.RunHooks(PreToolUse, HookContext{ToolName: "bash"})
	if r.Blocked {
		t.Error("未受信不应执行钩子（不应被阻断）")
	}
}

func TestSDKModeBypassesTrust(t *testing.T) {
	dir := t.TempDir()
	writeHookConfig(t, dir, map[string][]map[string]string{PreToolUse: cmdHook(helperHook("exit0"))})
	mgr := NewHookManager(dir, "", true) // sdk_mode
	if !mgr.IsActive() {
		t.Error("sdk_mode 应绕过信任门，IsActive 为 true")
	}
}

// =========================================================================
// matcher
// =========================================================================

func TestMatcherExactMatch(t *testing.T) {
	dir := trustedWorkdir(t)
	writeHookConfig(t, dir, map[string][]map[string]string{
		PreToolUse: {{"matcher": "bash", "command": helperHook("inject2")}},
	})
	mgr := NewHookManager(dir, "", false)
	r := mgr.RunHooks(PreToolUse, HookContext{ToolName: "bash"})
	if len(r.Messages) != 1 || r.Messages[0] != "inject-msg" {
		t.Errorf("匹配 bash 应注入 inject-msg，得到 %v", r.Messages)
	}
	r = mgr.RunHooks(PreToolUse, HookContext{ToolName: "read_file"})
	if len(r.Messages) != 0 {
		t.Errorf("不匹配 read_file 不应注入，得到 %v", r.Messages)
	}
}

func TestMatcherWildcard(t *testing.T) {
	dir := trustedWorkdir(t)
	writeHookConfig(t, dir, map[string][]map[string]string{
		PreToolUse: {{"matcher": "*", "command": helperHook("inject2")}},
	})
	mgr := NewHookManager(dir, "", false)
	r := mgr.RunHooks(PreToolUse, HookContext{ToolName: "anything"})
	if len(r.Messages) != 1 || r.Messages[0] != "inject-msg" {
		t.Errorf("通配符应对任意工具注入，得到 %v", r.Messages)
	}
}

// matches 纯函数
func TestMatchesPure(t *testing.T) {
	cases := []struct {
		matcher, tool string
		want          bool
	}{
		{"*", "bash", true},
		{"", "bash", true},
		{"bash", "bash", true},
		{"bash", "read_file", false},
	}
	for _, c := range cases {
		if got := matches(hookDef{Matcher: c.matcher}, HookContext{ToolName: c.tool}); got != c.want {
			t.Errorf("matches(matcher=%q, tool=%q) = %v, 期望 %v", c.matcher, c.tool, got, c.want)
		}
	}
}

// =========================================================================
// exit code 0 / 1 / 2 / 异常
// =========================================================================

func TestExit0Silent(t *testing.T) {
	dir := trustedWorkdir(t)
	writeHookConfig(t, dir, map[string][]map[string]string{PreToolUse: cmdHook(helperHook("exit0"))})
	mgr := NewHookManager(dir, "", false)
	r := mgr.RunHooks(PreToolUse, HookContext{ToolName: "bash"})
	if r.Blocked || len(r.Messages) != 0 || r.UpdatedInput != nil {
		t.Errorf("exit0 静默应空 result，得到 %+v", r)
	}
}

func TestExit0UpdatedInput(t *testing.T) {
	dir := trustedWorkdir(t)
	writeHookConfig(t, dir, map[string][]map[string]string{PreToolUse: cmdHook(helperHook("upd_input"))})
	mgr := NewHookManager(dir, "", false)
	r := mgr.RunHooks(PreToolUse, HookContext{ToolName: "bash", ToolInput: map[string]interface{}{"command": "rm -rf /"}})
	if r.UpdatedInput == nil || r.UpdatedInput["command"] != "ls" {
		t.Errorf("updatedInput 应被解析为 {command: ls}，得到 %v", r.UpdatedInput)
	}
}

func TestExit0AdditionalContext(t *testing.T) {
	dir := trustedWorkdir(t)
	writeHookConfig(t, dir, map[string][]map[string]string{PreToolUse: cmdHook(helperHook("add_ctx"))})
	mgr := NewHookManager(dir, "", false)
	r := mgr.RunHooks(PreToolUse, HookContext{ToolName: "bash"})
	if len(r.Messages) != 1 || r.Messages[0] != "ctx" {
		t.Errorf("additionalContext 应注入 ctx，得到 %v", r.Messages)
	}
}

func TestExit0PermissionDeny(t *testing.T) {
	dir := trustedWorkdir(t)
	writeHookConfig(t, dir, map[string][]map[string]string{PreToolUse: cmdHook(helperHook("deny"))})
	mgr := NewHookManager(dir, "", false)
	r := mgr.RunHooks(PreToolUse, HookContext{ToolName: "bash"})
	if !r.Blocked || r.PermissionOverride != "deny" {
		t.Errorf("permissionDecision=deny 应阻断且 override=deny，得到 %+v", r)
	}
}

func TestExit1BlocksPreToolUse(t *testing.T) {
	dir := trustedWorkdir(t)
	writeHookConfig(t, dir, map[string][]map[string]string{PreToolUse: cmdHook(helperHook("blockmsg"))})
	mgr := NewHookManager(dir, "", false)
	r := mgr.RunHooks(PreToolUse, HookContext{ToolName: "bash"})
	if !r.Blocked || !strings.Contains(r.BlockReason, "blocked-reason") {
		t.Errorf("exit1 在 PreToolUse 应阻断且带原因，得到 %+v", r)
	}
}

func TestExit1OnPostToolUseDegradesToInject(t *testing.T) {
	dir := trustedWorkdir(t)
	writeHookConfig(t, dir, map[string][]map[string]string{PostToolUse: cmdHook(helperHook("post_block"))})
	mgr := NewHookManager(dir, "", false)
	r := mgr.RunHooks(PostToolUse, HookContext{ToolName: "bash"})
	if r.Blocked {
		t.Error("PostToolUse 不可阻断，exit1 应退化为 inject")
	}
	if len(r.Messages) == 0 || !strings.Contains(r.Messages[0], "post-blocked") {
		t.Errorf("exit1 退化的 inject 应含 post-blocked，得到 %v", r.Messages)
	}
}

func TestExit2Injects(t *testing.T) {
	dir := trustedWorkdir(t)
	writeHookConfig(t, dir, map[string][]map[string]string{PreToolUse: cmdHook(helperHook("inject2"))})
	mgr := NewHookManager(dir, "", false)
	r := mgr.RunHooks(PreToolUse, HookContext{ToolName: "bash"})
	if r.Blocked || len(r.Messages) != 1 || r.Messages[0] != "inject-msg" {
		t.Errorf("exit2 应注入 inject-msg 不阻断，得到 %+v", r)
	}
}

func TestUnexpectedExitCodeTreatedAsZero(t *testing.T) {
	dir := trustedWorkdir(t)
	writeHookConfig(t, dir, map[string][]map[string]string{PreToolUse: cmdHook(helperHook("weird"))})
	mgr := NewHookManager(dir, "", false)
	r := mgr.RunHooks(PreToolUse, HookContext{ToolName: "bash"})
	if r.Blocked || len(r.Messages) != 0 {
		t.Errorf("意外退出码(99)应按 0 处理，得到 %+v", r)
	}
}

// =========================================================================
// 串行 + 阻断早退
// =========================================================================

func TestMultipleHooksBlockStopsChain(t *testing.T) {
	dir := trustedWorkdir(t)
	writeHookConfig(t, dir, map[string][]map[string]string{
		PreToolUse: {{"command": helperHook("blockmsg")}, {"command": helperHook("touch")}},
	})
	mgr := NewHookManager(dir, "", false)
	r := mgr.RunHooks(PreToolUse, HookContext{ToolName: "bash"})
	if !r.Blocked {
		t.Error("第一个钩子 exit1 应阻断")
	}
	if _, err := os.Stat(filepath.Join(dir, "second_ran.txt")); err == nil {
		t.Error("阻断后第二个钩子不应被执行")
	}
}

// =========================================================================
// 环境变量往返（子进程读 HOOK_* 并 dump 回文件）
// =========================================================================

func TestEnvVarsPassedToHook(t *testing.T) {
	dir := trustedWorkdir(t)
	writeHookConfig(t, dir, map[string][]map[string]string{PreToolUse: cmdHook(helperHook("dumpenv"))})
	mgr := NewHookManager(dir, "", false)
	mgr.RunHooks(PreToolUse, HookContext{
		AgentRole: "subagent", ToolName: "bash",
		ToolInput: map[string]interface{}{"command": "ls"}, Round: 7,
	})
	m := readEnvDump(t, dir, PreToolUse)
	wantEnv(t, m, "HOOK_TOOL_NAME", "bash")
	wantEnv(t, m, "HOOK_AGENT_ROLE", "subagent")
	wantEnv(t, m, "HOOK_ROUND", "7")
	var inp map[string]interface{}
	if err := json.Unmarshal([]byte(m["HOOK_TOOL_INPUT"]), &inp); err != nil || inp["command"] != "ls" {
		t.Errorf("HOOK_TOOL_INPUT 应为 {command: ls}，得到 %q", m["HOOK_TOOL_INPUT"])
	}
}

func TestPostToolUseCarriesStatusAndDuration(t *testing.T) {
	dir := trustedWorkdir(t)
	writeHookConfig(t, dir, map[string][]map[string]string{PostToolUse: cmdHook(helperHook("dumpenv"))})
	mgr := NewHookManager(dir, "", false)
	mgr.RunHooks(PostToolUse, HookContext{
		ToolName: "bash", ToolOutputText: "hello world",
		ToolOutputStatus: "CHANGED", DurationMS: 42,
	})
	m := readEnvDump(t, dir, PostToolUse)
	wantEnv(t, m, "HOOK_OUTPUT_STATUS", "CHANGED")
	wantEnv(t, m, "HOOK_DURATION_MS", "42")
	wantEnv(t, m, "HOOK_TOOL_OUTPUT", "hello world")
}

// =========================================================================
// 不支持的事件
// =========================================================================

func TestUnknownEventReturnsEmpty(t *testing.T) {
	dir := trustedWorkdir(t)
	writeHookConfig(t, dir, map[string][]map[string]string{PreToolUse: cmdHook(helperHook("exit0"))})
	mgr := NewHookManager(dir, "", false)
	r := mgr.RunHooks("NonExistent", HookContext{ToolName: "bash"})
	if r.Blocked || len(r.Messages) != 0 {
		t.Errorf("未知事件应返回空 result，得到 %+v", r)
	}
}

// =========================================================================
// Phase 2 各事件 env 注入
// =========================================================================

func TestUserPromptSubmitPassesPrompt(t *testing.T) {
	dir := trustedWorkdir(t)
	writeHookConfig(t, dir, map[string][]map[string]string{UserPromptSubmit: cmdHook(helperHook("dumpenv"))})
	mgr := NewHookManager(dir, "", false)
	mgr.RunHooks(UserPromptSubmit, HookContext{UserPrompt: "hello world"})
	m := readEnvDump(t, dir, UserPromptSubmit)
	wantEnv(t, m, "HOOK_USER_PROMPT", "hello world")
}

func TestUserPromptSubmitIsBlockable(t *testing.T) {
	dir := trustedWorkdir(t)
	writeHookConfig(t, dir, map[string][]map[string]string{UserPromptSubmit: cmdHook(helperHook("blockmsg"))})
	mgr := NewHookManager(dir, "", false)
	r := mgr.RunHooks(UserPromptSubmit, HookContext{UserPrompt: "anything"})
	if !r.Blocked || !strings.Contains(r.BlockReason, "blocked-reason") {
		t.Errorf("UserPromptSubmit 应可阻断，得到 %+v", r)
	}
}

func TestStopCarriesOutcome(t *testing.T) {
	dir := trustedWorkdir(t)
	writeHookConfig(t, dir, map[string][]map[string]string{Stop: cmdHook(helperHook("dumpenv"))})
	mgr := NewHookManager(dir, "", false)
	mgr.RunHooks(Stop, HookContext{Outcome: "final answer"})
	m := readEnvDump(t, dir, Stop)
	wantEnv(t, m, "HOOK_OUTCOME", "final answer")
}

func TestStopExit1DegradesToInject(t *testing.T) {
	dir := trustedWorkdir(t)
	writeHookConfig(t, dir, map[string][]map[string]string{Stop: cmdHook(helperHook("stop_block"))})
	mgr := NewHookManager(dir, "", false)
	r := mgr.RunHooks(Stop, HookContext{})
	if r.Blocked {
		t.Error("Stop 不可阻断")
	}
	if len(r.Messages) != 1 || r.Messages[0] != "non-blockable" {
		t.Errorf("Stop exit1 应退化为 inject non-blockable，得到 %v", r.Messages)
	}
}

func TestSubagentStopCarriesAgentType(t *testing.T) {
	dir := trustedWorkdir(t)
	writeHookConfig(t, dir, map[string][]map[string]string{SubagentStop: cmdHook(helperHook("dumpenv"))})
	mgr := NewHookManager(dir, "", false)
	mgr.RunHooks(SubagentStop, HookContext{AgentRole: "subagent", AgentType: "Explore", Outcome: "done"})
	m := readEnvDump(t, dir, SubagentStop)
	wantEnv(t, m, "HOOK_AGENT_TYPE", "Explore")
	wantEnv(t, m, "HOOK_OUTCOME", "done")
	wantEnv(t, m, "HOOK_AGENT_ROLE", "subagent")
}

func TestPreCompactCarriesCounts(t *testing.T) {
	dir := trustedWorkdir(t)
	writeHookConfig(t, dir, map[string][]map[string]string{PreCompact: cmdHook(helperHook("dumpenv"))})
	mgr := NewHookManager(dir, "", false)
	mgr.RunHooks(PreCompact, HookContext{MessageCount: 42, TokenEstimate: 12345})
	m := readEnvDump(t, dir, PreCompact)
	wantEnv(t, m, "HOOK_MESSAGE_COUNT", "42")
	wantEnv(t, m, "HOOK_TOKEN_ESTIMATE", "12345")
}

func TestLLMRequestResponseEnv(t *testing.T) {
	dir := trustedWorkdir(t)
	writeHookConfig(t, dir, map[string][]map[string]string{
		LLMRequest:  cmdHook(helperHook("dumpenv")),
		LLMResponse: cmdHook(helperHook("dumpenv")),
	})
	mgr := NewHookManager(dir, "", false)
	mgr.RunHooks(LLMRequest, HookContext{LLMModel: "gpt-5.4", MessageCount: 3})
	mgr.RunHooks(LLMResponse, HookContext{
		LLMModel: "gpt-5.4", LLMStopReason: "end_turn",
		LLMInputTokens: 120, LLMOutputTokens: 80, LLMDurationMS: 512,
	})
	req := readEnvDump(t, dir, LLMRequest)
	wantEnv(t, req, "HOOK_LLM_MODEL", "gpt-5.4")
	wantEnv(t, req, "HOOK_MESSAGE_COUNT", "3")
	res := readEnvDump(t, dir, LLMResponse)
	wantEnv(t, res, "HOOK_LLM_MODEL", "gpt-5.4")
	wantEnv(t, res, "HOOK_LLM_STOP_REASON", "end_turn")
	wantEnv(t, res, "HOOK_LLM_INPUT_TOKENS", "120")
	wantEnv(t, res, "HOOK_LLM_OUTPUT_TOKENS", "80")
	wantEnv(t, res, "HOOK_LLM_DURATION_MS", "512")
}

func TestGuardTriggeredCarriesReasonAndMetric(t *testing.T) {
	dir := trustedWorkdir(t)
	writeHookConfig(t, dir, map[string][]map[string]string{GuardTriggered: cmdHook(helperHook("dumpenv"))})
	mgr := NewHookManager(dir, "", false)
	mgr.RunHooks(GuardTriggered, HookContext{GuardReason: "Loop detected: bash", GuardMetric: "loop_detected"})
	m := readEnvDump(t, dir, GuardTriggered)
	wantEnv(t, m, "HOOK_GUARD_REASON", "Loop detected: bash")
	wantEnv(t, m, "HOOK_GUARD_METRIC", "loop_detected")
}

// =========================================================================
// SessionEnd 1.5s 超时（验证 runWithTimeout 修复：超时 → 跳过、不注入）
// =========================================================================

func TestSessionEndHasShortTimeout(t *testing.T) {
	dir := trustedWorkdir(t)
	writeHookConfig(t, dir, map[string][]map[string]string{SessionEnd: cmdHook(helperHook("slow"))})
	mgr := NewHookManager(dir, "", false)
	start := time.Now()
	r := mgr.RunHooks(SessionEnd, HookContext{})
	elapsed := time.Since(start)
	// 钩子 sleep 3s，SessionEnd 超时 1.5s → 被切断：不注入、不阻断。
	if len(r.Messages) != 0 {
		t.Errorf("SessionEnd 超时不应注入消息，得到 %v", r.Messages)
	}
	if r.Blocked {
		t.Error("SessionEnd 超时不应阻断")
	}
	// 不卡精确 wall-clock（孤儿管道），但 RunHooks 本身应在远小于 3s 内返回。
	if elapsed > 2500*time.Millisecond {
		t.Errorf("RunHooks 应在 ~1.5s 切断，实际耗时 %v", elapsed)
	}
}

// =========================================================================
// applyStructuredStdout 纯函数
// =========================================================================

func TestApplyStructuredStdoutPure(t *testing.T) {
	// updatedInput + 链式更新 ctx
	var res HookResult
	ctx := HookContext{ToolInput: map[string]interface{}{"command": "rm"}}
	applyStructuredStdout(`{"updatedInput":{"command":"ls"}}`, &res, &ctx)
	if res.UpdatedInput == nil || res.UpdatedInput["command"] != "ls" {
		t.Errorf("updatedInput 未解析: %v", res.UpdatedInput)
	}
	if ctx.ToolInput["command"] != "ls" {
		t.Error("应同步更新 ctx.ToolInput 供链式钩子看到最新值")
	}

	// additionalContext
	res = HookResult{}
	applyStructuredStdout(`{"additionalContext":"hi"}`, &res, &ctx)
	if len(res.Messages) != 1 || res.Messages[0] != "hi" {
		t.Errorf("additionalContext 未注入: %v", res.Messages)
	}

	// permissionDecision deny
	res = HookResult{}
	applyStructuredStdout(`{"permissionDecision":"deny"}`, &res, &ctx)
	if !res.Blocked || res.PermissionOverride != "deny" {
		t.Errorf("deny 应阻断: %+v", res)
	}

	// permissionDecision allow（不阻断）
	res = HookResult{}
	applyStructuredStdout(`{"permissionDecision":"allow"}`, &res, &ctx)
	if res.Blocked || res.PermissionOverride != "allow" {
		t.Errorf("allow 不应阻断: %+v", res)
	}

	// 非法 JSON / 空串 → 不变更、不 panic
	res = HookResult{}
	applyStructuredStdout(`not json`, &res, &ctx)
	applyStructuredStdout(``, &res, &ctx)
	applyStructuredStdout(`[1,2,3]`, &res, &ctx) // 非 dict
	if res.Blocked || res.UpdatedInput != nil || len(res.Messages) != 0 {
		t.Errorf("非法/非 dict 输入不应变更 result: %+v", res)
	}
}

// =========================================================================
// buildEnv 纯函数（全事件 env 矩阵；快、精确，不依赖子进程）
// =========================================================================

func envMap(pairs []string) map[string]string {
	m := map[string]string{}
	for _, kv := range pairs {
		if i := strings.IndexByte(kv, '='); i >= 0 {
			m[kv[:i]] = kv[i+1:]
		}
	}
	return m
}

func TestBuildEnvMatrix(t *testing.T) {
	m := &HookManager{workDir: "/w"}

	// PreToolUse：tool/role/round/call_index/input
	e := envMap(m.buildEnv(PreToolUse, HookContext{
		AgentRole: "subagent", ToolName: "bash",
		ToolInput: map[string]interface{}{"command": "ls"}, Round: 7, CallIndex: 2,
	}))
	wantEnv(t, e, "HOOK_EVENT", "PreToolUse")
	wantEnv(t, e, "HOOK_AGENT_ROLE", "subagent")
	wantEnv(t, e, "HOOK_TOOL_NAME", "bash")
	wantEnv(t, e, "HOOK_ROUND", "7")
	wantEnv(t, e, "HOOK_CALL_INDEX", "2")

	// 空 AgentRole → 默认 lead；CallIndex=0 但 PreToolUse 仍带 HOOK_CALL_INDEX=0
	e = envMap(m.buildEnv(PreToolUse, HookContext{ToolName: "bash"}))
	wantEnv(t, e, "HOOK_AGENT_ROLE", "lead")
	wantEnv(t, e, "HOOK_CALL_INDEX", "0")

	// PostToolUse
	e = envMap(m.buildEnv(PostToolUse, HookContext{
		ToolName: "bash", ToolOutputText: "hello world", ToolOutputStatus: "CHANGED", DurationMS: 42,
	}))
	wantEnv(t, e, "HOOK_OUTPUT_STATUS", "CHANGED")
	wantEnv(t, e, "HOOK_DURATION_MS", "42")
	wantEnv(t, e, "HOOK_TOOL_OUTPUT", "hello world")

	// UserPromptSubmit
	e = envMap(m.buildEnv(UserPromptSubmit, HookContext{UserPrompt: "hi there"}))
	wantEnv(t, e, "HOOK_USER_PROMPT", "hi there")

	// Stop / SubagentStop
	e = envMap(m.buildEnv(SubagentStop, HookContext{AgentRole: "subagent", AgentType: "Explore", Outcome: "done"}))
	wantEnv(t, e, "HOOK_AGENT_TYPE", "Explore")
	wantEnv(t, e, "HOOK_OUTCOME", "done")

	// PreCompact
	e = envMap(m.buildEnv(PreCompact, HookContext{MessageCount: 42, TokenEstimate: 12345}))
	wantEnv(t, e, "HOOK_MESSAGE_COUNT", "42")
	wantEnv(t, e, "HOOK_TOKEN_ESTIMATE", "12345")

	// LLMRequest / LLMResponse
	e = envMap(m.buildEnv(LLMRequest, HookContext{LLMModel: "gpt-5.4", MessageCount: 3}))
	wantEnv(t, e, "HOOK_LLM_MODEL", "gpt-5.4")
	wantEnv(t, e, "HOOK_MESSAGE_COUNT", "3")
	e = envMap(m.buildEnv(LLMResponse, HookContext{
		LLMModel: "gpt-5.4", LLMStopReason: "end_turn", LLMInputTokens: 120, LLMOutputTokens: 80, LLMDurationMS: 512,
	}))
	wantEnv(t, e, "HOOK_LLM_STOP_REASON", "end_turn")
	wantEnv(t, e, "HOOK_LLM_INPUT_TOKENS", "120")
	wantEnv(t, e, "HOOK_LLM_OUTPUT_TOKENS", "80")
	wantEnv(t, e, "HOOK_LLM_DURATION_MS", "512")

	// GuardTriggered
	e = envMap(m.buildEnv(GuardTriggered, HookContext{GuardReason: "Loop detected: bash", GuardMetric: "loop_detected"}))
	wantEnv(t, e, "HOOK_GUARD_REASON", "Loop detected: bash")
	wantEnv(t, e, "HOOK_GUARD_METRIC", "loop_detected")

	// Extra 兜底 → HOOK_EXTRA_<KEY>
	e = envMap(m.buildEnv(SessionStart, HookContext{Extra: map[string]interface{}{"foo": "bar"}}))
	wantEnv(t, e, "HOOK_EXTRA_FOO", "bar")
}

// =========================================================================
// ExtractToolStatus / StringifyToolOutput 纯函数
// =========================================================================

func TestExtractToolStatusAndStringify(t *testing.T) {
	if ExtractToolStatus(nil) != "UNKNOWN" {
		t.Error("nil → UNKNOWN")
	}
	cases := []struct {
		r    *loopctl.ToolResult
		want string
	}{
		{&loopctl.ToolResult{Done: true}, "DONE"},
		{&loopctl.ToolResult{Error: true}, "ERROR"},
		{&loopctl.ToolResult{Changed: true}, "CHANGED"},
		{&loopctl.ToolResult{}, "NO_CHANGE"},
	}
	for _, c := range cases {
		if got := ExtractToolStatus(c.r); got != c.want {
			t.Errorf("ExtractToolStatus(%+v) = %s, 期望 %s", c.r, got, c.want)
		}
	}
	// StringifyToolOutput：string 透传 + text block 拼接（image block 忽略）
	if StringifyToolOutput("plain") != "plain" {
		t.Error("string 应透传")
	}
	blocks := []map[string]interface{}{
		{"type": "text", "text": "hi"},
		{"type": "image", "source": map[string]interface{}{}},
	}
	if !strings.Contains(StringifyToolOutput(blocks), "hi") {
		t.Errorf("text block 应被拼出，得到 %q", StringifyToolOutput(blocks))
	}
}

// =========================================================================
// 全局 HookManager 注册
// =========================================================================

func TestFireHookWithoutManager(t *testing.T) {
	prev := GetCurrentHookManager()
	defer SetCurrentHookManager(prev)
	SetCurrentHookManager(nil)
	r := FireHook(PreCompact, HookContext{MessageCount: 1})
	if r.Blocked || len(r.Messages) != 0 {
		t.Errorf("未注册 manager 时 FireHook 应返回空 result，得到 %+v", r)
	}
}

func TestFireHookUsesRegisteredManager(t *testing.T) {
	dir := trustedWorkdir(t)
	writeHookConfig(t, dir, map[string][]map[string]string{PreCompact: cmdHook(helperHook("touch"))})
	mgr := NewHookManager(dir, "", false)
	prev := GetCurrentHookManager()
	defer SetCurrentHookManager(prev)
	SetCurrentHookManager(mgr)
	FireHook(PreCompact, HookContext{MessageCount: 1})
	if _, err := os.Stat(filepath.Join(dir, "second_ran.txt")); err != nil {
		t.Errorf("注册后 FireHook 应走全局实例并执行钩子（touch 文件应存在）: %v", err)
	}
}
