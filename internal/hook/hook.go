// Package hook 实现 atlas 生命周期钩子机制。
package hook

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"atlas/internal/loopctl"
)

const (
	SessionStart     = "SessionStart"
	PreToolUse       = "PreToolUse"
	PostToolUse      = "PostToolUse"
	UserPromptSubmit = "UserPromptSubmit"
	Stop             = "Stop"
	SessionEnd       = "SessionEnd"
	SubagentStop     = "SubagentStop"
	PreCompact       = "PreCompact"
	LLMRequest       = "LLMRequest"
	LLMResponse      = "LLMResponse"
	GuardTriggered   = "GuardTriggered"

	HookTimeout     = 30 * time.Second
	HookEnvValueMax = 10000
)

var hookEvents = []string{
	SessionStart, PreToolUse, PostToolUse,
	UserPromptSubmit, Stop, SessionEnd, SubagentStop,
	PreCompact, LLMRequest, LLMResponse, GuardTriggered,
}

var blockableEvents = map[string]bool{PreToolUse: true, UserPromptSubmit: true}

type HookContext struct {
	AgentRole string
	CWD       string

	ToolName         string
	ToolInput        map[string]interface{}
	Round            int
	CallIndex        int
	ToolOutputText   string
	ToolOutputStatus string
	DurationMS       int64
	Error            string

	UserPrompt      string
	Outcome         string
	AgentType       string
	MessageCount    int
	TokenEstimate   int
	LLMModel        string
	LLMStopReason   string
	LLMInputTokens  int
	LLMOutputTokens int
	LLMDurationMS   int64
	GuardReason     string
	GuardMetric     string
	Extra           map[string]interface{}
}

type HookResult struct {
	Blocked            bool
	BlockReason        string
	Messages           []string
	UpdatedInput       map[string]interface{}
	PermissionOverride string
}

type hookDef struct {
	Matcher string `json:"matcher"`
	Command string `json:"command"`
}

type configFile struct {
	Hooks map[string][]hookDef `json:"hooks"`
}

type HookManager struct {
	workDir    string
	sdkMode    bool
	configPath string
	hooks      map[string][]hookDef
}

func NewHookManager(workDir string, configPath string, sdkMode bool) *HookManager {
	m := &HookManager{
		workDir: workDir,
		sdkMode: sdkMode,
		hooks:   map[string][]hookDef{},
	}
	for _, e := range hookEvents {
		m.hooks[e] = nil
	}
	m.configPath = m.resolveConfigPath(configPath)
	m.loadConfig()
	return m
}

func (m *HookManager) resolveConfigPath(explicit string) string {
	if explicit != "" {
		return explicit
	}
	primary := filepath.Join(m.workDir, ".claude", "hooks.json")
	if _, err := os.Stat(primary); err == nil {
		return primary
	}
	fallback := filepath.Join(m.workDir, ".hooks.json")
	if _, err := os.Stat(fallback); err == nil {
		return fallback
	}
	return primary
}

func (m *HookManager) loadConfig() {
	data, err := os.ReadFile(m.configPath)
	if err != nil {
		return
	}
	var cfg configFile
	if err := json.Unmarshal(data, &cfg); err != nil {
		fmt.Fprintf(os.Stderr, "[hooks] config error at %s: %v\n", m.configPath, err)
		return
	}
	for _, e := range hookEvents {
		m.hooks[e] = append([]hookDef{}, cfg.Hooks[e]...)
	}
}

func (m *HookManager) trusted() bool {
	if m == nil {
		return false
	}
	if m.sdkMode {
		return true
	}
	_, err := os.Stat(filepath.Join(m.workDir, ".claude", ".claude_trusted"))
	return err == nil
}

func (m *HookManager) IsActive() bool {
	if !m.trusted() {
		return false
	}
	for _, e := range hookEvents {
		if len(m.hooks[e]) > 0 {
			return true
		}
	}
	return false
}

func (m *HookManager) RunHooks(event string, ctx HookContext) (res HookResult) {
	defer func() {
		if r := recover(); r != nil {
			fmt.Fprintf(os.Stderr, "[hook:%s] unexpected panic: %v\n%s\n", event, r, debug.Stack())
			res = HookResult{}
		}
	}()
	if m == nil || !containsEvent(event) || !m.trusted() {
		return HookResult{}
	}
	hooks := m.hooks[event]
	if len(hooks) == 0 {
		return HookResult{}
	}
	timeout := HookTimeout
	if event == SessionEnd {
		timeout = 1500 * time.Millisecond
	}
	if ctx.AgentRole == "" {
		ctx.AgentRole = "lead"
	}
	if ctx.CWD == "" {
		ctx.CWD = m.workDir
	}

	for _, hd := range hooks {
		if !matches(hd, ctx) || hd.Command == "" {
			continue
		}
		cmd := shellCommand(hd.Command)
		cmd.Dir = m.workDir
		cmd.Env = m.buildEnv(event, ctx)
		out, timedOut, err := runWithTimeout(cmd, timeout)
		if timedOut {
			fmt.Fprintf(os.Stderr, "[hook:%s] timeout (%.1fs): %s\n", event, timeout.Seconds(), hd.Command)
			continue
		}
		if err != nil {
			fmt.Fprintf(os.Stderr, "[hook:%s] error: %v (cmd=%s)\n", event, err, hd.Command)
			continue
		}
		stdout := string(out.stdout)
		stderr := strings.TrimSpace(string(out.stderr))
		switch out.code {
		case 0:
			applyStructuredStdout(stdout, &res, &ctx)
		case 1:
			reason := stderr
			if reason == "" {
				reason = "Blocked by hook"
			}
			if blockableEvents[event] {
				res.Blocked = true
				res.BlockReason = reason
				return res
			}
			res.Messages = append(res.Messages, reason)
		case 2:
			if stderr != "" {
				res.Messages = append(res.Messages, stderr)
			}
		default:
			applyStructuredStdout(stdout, &res, &ctx)
		}
	}
	return res
}

func containsEvent(event string) bool {
	for _, e := range hookEvents {
		if e == event {
			return true
		}
	}
	return false
}

func matches(hd hookDef, ctx HookContext) bool {
	matcher := hd.Matcher
	if matcher == "" || matcher == "*" {
		return true
	}
	return matcher == ctx.ToolName
}

func (m *HookManager) buildEnv(event string, ctx HookContext) []string {
	env := os.Environ()
	add := func(k, v string) {
		if len(v) > HookEnvValueMax {
			v = v[:HookEnvValueMax]
		}
		env = append(env, k+"="+v)
	}
	add("HOOK_EVENT", event)
	add("HOOK_AGENT_ROLE", defaultString(ctx.AgentRole, "lead"))
	if ctx.CWD != "" {
		add("HOOK_CWD", ctx.CWD)
	}
	if ctx.ToolName != "" {
		add("HOOK_TOOL_NAME", ctx.ToolName)
	}
	if len(ctx.ToolInput) > 0 {
		if b, err := json.Marshal(ctx.ToolInput); err == nil {
			add("HOOK_TOOL_INPUT", string(b))
		}
	}
	if ctx.Round != 0 {
		add("HOOK_ROUND", fmt.Sprintf("%d", ctx.Round))
	}
	if ctx.CallIndex != 0 || event == PreToolUse || event == PostToolUse {
		add("HOOK_CALL_INDEX", fmt.Sprintf("%d", ctx.CallIndex))
	}
	if event == PostToolUse {
		add("HOOK_TOOL_OUTPUT", ctx.ToolOutputText)
		add("HOOK_OUTPUT_STATUS", ctx.ToolOutputStatus)
		add("HOOK_DURATION_MS", fmt.Sprintf("%d", ctx.DurationMS))
		if ctx.Error != "" {
			add("HOOK_ERROR", ctx.Error)
		}
	}
	if event == UserPromptSubmit {
		add("HOOK_USER_PROMPT", ctx.UserPrompt)
	}
	if (event == Stop || event == SubagentStop) && ctx.Outcome != "" {
		add("HOOK_OUTCOME", ctx.Outcome)
	}
	if event == SubagentStop && ctx.AgentType != "" {
		add("HOOK_AGENT_TYPE", ctx.AgentType)
	}
	if event == PreCompact {
		add("HOOK_MESSAGE_COUNT", fmt.Sprintf("%d", ctx.MessageCount))
		add("HOOK_TOKEN_ESTIMATE", fmt.Sprintf("%d", ctx.TokenEstimate))
	}
	if event == LLMRequest || event == LLMResponse {
		if ctx.LLMModel != "" {
			add("HOOK_LLM_MODEL", ctx.LLMModel)
		}
		if ctx.MessageCount != 0 {
			add("HOOK_MESSAGE_COUNT", fmt.Sprintf("%d", ctx.MessageCount))
		}
	}
	if event == LLMResponse {
		if ctx.LLMStopReason != "" {
			add("HOOK_LLM_STOP_REASON", ctx.LLMStopReason)
		}
		add("HOOK_LLM_INPUT_TOKENS", fmt.Sprintf("%d", ctx.LLMInputTokens))
		add("HOOK_LLM_OUTPUT_TOKENS", fmt.Sprintf("%d", ctx.LLMOutputTokens))
		add("HOOK_LLM_DURATION_MS", fmt.Sprintf("%d", ctx.LLMDurationMS))
	}
	if event == GuardTriggered {
		add("HOOK_GUARD_REASON", ctx.GuardReason)
		if ctx.GuardMetric != "" {
			add("HOOK_GUARD_METRIC", ctx.GuardMetric)
		}
	}
	for k, v := range ctx.Extra {
		add("HOOK_EXTRA_"+strings.ToUpper(k), fmt.Sprint(v))
	}
	return env
}

func applyStructuredStdout(stdout string, res *HookResult, ctx *HookContext) {
	stdout = strings.TrimSpace(stdout)
	if stdout == "" {
		return
	}
	var payload map[string]interface{}
	if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
		return
	}
	if v, ok := payload["updatedInput"].(map[string]interface{}); ok {
		res.UpdatedInput = v
		ctx.ToolInput = v
	}
	if v, ok := payload["additionalContext"].(string); ok {
		res.Messages = append(res.Messages, v)
	}
	if v, ok := payload["permissionDecision"]; ok {
		decision := strings.ToLower(fmt.Sprint(v))
		if decision == "allow" || decision == "deny" {
			res.PermissionOverride = decision
			if decision == "deny" {
				res.Blocked = true
				if res.BlockReason == "" {
					res.BlockReason = "permissionDecision=deny"
				}
			}
		}
	}
}

type cmdOutput struct {
	stdout []byte
	stderr []byte
	code   int
}

func runWithTimeout(cmd *exec.Cmd, timeout time.Duration) (cmdOutput, bool, error) {
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		return cmdOutput{}, false, err
	}
	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		return cmdOutput{}, false, err
	}
	if err := cmd.Start(); err != nil {
		return cmdOutput{}, false, err
	}
	var stdout, stderr []byte
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); stdout, _ = readAllLimited(stdoutPipe, HookEnvValueMax*2) }()
	go func() { defer wg.Done(); stderr, _ = readAllLimited(stderrPipe, HookEnvValueMax*2) }()

	waitErr := make(chan error, 1)
	go func() { waitErr <- cmd.Wait() }()

	select {
	case err := <-waitErr:
		wg.Wait() // 子进程已退出 → 管道写端关闭 → 读 goroutine 随即结束（happens-before）
		code := 0
		if err != nil {
			if exitErr, ok := err.(*exec.ExitError); ok {
				code = exitErr.ExitCode()
			} else {
				return cmdOutput{}, false, err
			}
		}
		return cmdOutput{stdout: stdout, stderr: stderr, code: code}, false, nil
	case <-time.After(timeout):
		// 超时：杀 shell 并 reap（cmd.exe / sh 被杀后 Wait 很快返回）。
		// 故意不 wg.Wait()——Windows 下 shell=true 被杀后子进程可能成孤儿继续持有管道写端，
		// wg.Wait 会被堵到孤儿自然退出（CLAUDE.md 记录的老毛病）；超时路径直接放弃输出收尾。
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		<-waitErr
		return cmdOutput{}, true, nil
	}
}

func readAllLimited(r interface{ Read([]byte) (int, error) }, limit int) ([]byte, error) {
	buf := make([]byte, 0, 1024)
	tmp := make([]byte, 1024)
	for len(buf) < limit {
		n, err := r.Read(tmp)
		if n > 0 {
			remain := limit - len(buf)
			if n > remain {
				n = remain
			}
			buf = append(buf, tmp[:n]...)
		}
		if err != nil {
			return buf, nil
		}
	}
	return buf, nil
}

func defaultString(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

var (
	currentMu sync.RWMutex
	current   *HookManager
)

func SetCurrentHookManager(m *HookManager) {
	currentMu.Lock()
	defer currentMu.Unlock()
	current = m
}

func GetCurrentHookManager() *HookManager {
	currentMu.RLock()
	defer currentMu.RUnlock()
	return current
}

func FireHook(event string, ctx HookContext) HookResult {
	m := GetCurrentHookManager()
	if m == nil {
		return HookResult{}
	}
	return m.RunHooks(event, ctx)
}

func ExtractToolStatus(r *loopctl.ToolResult) string {
	if r == nil {
		return "UNKNOWN"
	}
	if r.Done {
		return "DONE"
	}
	if r.Error {
		return "ERROR"
	}
	if r.Changed {
		return "CHANGED"
	}
	return "NO_CHANGE"
}

func StringifyToolOutput(output interface{}) string {
	switch v := output.(type) {
	case string:
		return v
	case []map[string]interface{}:
		var parts []string
		for _, b := range v {
			if b["type"] == "text" {
				parts = append(parts, fmt.Sprint(b["text"]))
			}
		}
		if len(parts) > 0 {
			return strings.Join(parts, "\n")
		}
	}
	return fmt.Sprint(output)
}
