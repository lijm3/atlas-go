package managers

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"atlas/internal/compress"
	"atlas/internal/config"
	"atlas/internal/hook"
	"atlas/internal/llm"
	"atlas/internal/loopctl"
	"atlas/internal/store"
	"atlas/internal/tools"
)

// teammateMember 是队友配置项（持久化到 .team/config.json）。
type teammateMember struct {
	Name   string `json:"name"`
	Role   string `json:"role"`
	Status string `json:"status"` // working / idle / shutdown
}

type teamConfig struct {
	TeamName string            `json:"team_name"`
	Members  []*teammateMember `json:"members"`
}

// TeammateManager 是持久化 Agent 团队（对标 Python managers/teammate_manager.py）。
// Python 用 threading.Thread(daemon=True) + shutdown_request 轮询；这里每个队友一个
// goroutine，用 context.Context 做优雅关闭（方案 §4.7），同时保留 shutdown_request 消息检测。
type TeammateManager struct {
	store   *store.Store
	client  compress.Summarizer
	cfg     *config.Config
	cfgPath string

	mu      sync.Mutex
	config  *teamConfig
	cancels map[string]context.CancelFunc
}

// NewTeammateManager 构造队友管理器并加载 .team/config.json。
func NewTeammateManager(st *store.Store, client compress.Summarizer, cfg *config.Config) *TeammateManager {
	os.MkdirAll(cfg.TeamDir, 0o755)
	tm := &TeammateManager{
		store: st, client: client, cfg: cfg,
		cfgPath: filepath.Join(cfg.TeamDir, "config.json"),
		cancels: map[string]context.CancelFunc{},
	}
	tm.config = tm.load()
	return tm
}

func (tm *TeammateManager) load() *teamConfig {
	data, err := os.ReadFile(tm.cfgPath)
	if err != nil {
		return &teamConfig{TeamName: "default", Members: []*teammateMember{}}
	}
	var c teamConfig
	if json.Unmarshal(data, &c) != nil {
		return &teamConfig{TeamName: "default", Members: []*teammateMember{}}
	}
	if c.Members == nil {
		c.Members = []*teammateMember{}
	}
	return &c
}

// save 持久化 config（调用方持锁）。
func (tm *TeammateManager) save() {
	b, _ := json.MarshalIndent(tm.config, "", "  ")
	os.WriteFile(tm.cfgPath, b, 0o644)
}

func (tm *TeammateManager) find(name string) *teammateMember {
	for _, m := range tm.config.Members {
		if m.Name == name {
			return m
		}
	}
	return nil
}

// Spawn 派生队友 goroutine（对标 Python spawn）。已存在且非 idle/shutdown 则拒绝。
func (tm *TeammateManager) Spawn(name, role, prompt string) string {
	tm.mu.Lock()
	if m := tm.find(name); m != nil {
		if m.Status != "idle" && m.Status != "shutdown" {
			tm.mu.Unlock()
			return fmt.Sprintf("Error: '%s' is currently %s", name, m.Status)
		}
		m.Status = "working"
		m.Role = role
	} else {
		tm.config.Members = append(tm.config.Members, &teammateMember{Name: name, Role: role, Status: "working"})
	}
	tm.save()
	ctx, cancel := context.WithCancel(context.Background())
	tm.cancels[name] = cancel
	tm.mu.Unlock()

	go tm.loop(ctx, name, role, prompt)
	return fmt.Sprintf("Spawned '%s' (role: %s)", name, role)
}

func (tm *TeammateManager) setStatus(name, status string) {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	if m := tm.find(name); m != nil {
		m.Status = status
		tm.save()
	}
}

// List 列出所有队友（对标 Python list_all）。
func (tm *TeammateManager) List() string {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	if len(tm.config.Members) == 0 {
		return "No teammates."
	}
	lines := []string{"Team: " + tm.config.TeamName}
	for _, m := range tm.config.Members {
		lines = append(lines, fmt.Sprintf("  %s (%s): %s", m.Name, m.Role, m.Status))
	}
	return strings.Join(lines, "\n")
}

// MemberNames 返回所有队友名（broadcast 用）。
func (tm *TeammateManager) MemberNames() []string {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	names := make([]string, 0, len(tm.config.Members))
	for _, m := range tm.config.Members {
		names = append(names, m.Name)
	}
	return names
}

// ShutdownAll 取消所有队友 goroutine（repl 退出时优雅关闭，避免 goroutine 泄漏）。
func (tm *TeammateManager) ShutdownAll() {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	for _, cancel := range tm.cancels {
		cancel()
	}
}

// teammateWorkRounds / 轮询次数（对标 Python 工作 50 轮 + 空闲 IDLE_TIMEOUT/POLL_INTERVAL）。
const teammateWorkRounds = 50

// loop 是队友主循环（工作阶段 + 空闲阶段状态机，对标 Python _loop_inner）。
// 任何退出路径最终都把状态置 shutdown（defer），避免"线程死了但配置还显示 working"。
func (tm *TeammateManager) loop(ctx context.Context, name, role, prompt string) {
	defer tm.setStatus(name, "shutdown")

	// 队友视角的 SessionStart（goroutine 启动即触发，对标 Python _loop_inner）
	hook.FireHook(hook.SessionStart, hook.HookContext{AgentRole: name, CWD: tm.cfg.WorkDir})

	teamName := tm.config.TeamName
	sysPrompt := fmt.Sprintf("You are '%s', role: %s, team: %s. "+
		"Use idle when done with current work. You may auto-claim tasks.", name, role, teamName)

	d := teammateDispatcher(tm.cfg.WorkDir)
	toolSchemas := teammateToolSchemas(d)

	messages := []map[string]interface{}{{"role": "user", "content": prompt}}

	reinjectIdentity := func() {
		messages = append([]map[string]interface{}{
			{"role": "user", "content": fmt.Sprintf("<identity>You are '%s', role: %s, team: %s.</identity>", name, role, teamName)},
			{"role": "assistant", "content": fmt.Sprintf("I am %s. Continuing.", name)},
		}, messages...)
	}
	maybeCompress := func() {
		compress.Microcompact(messages)
		if compress.EstimateTokens(messages) > tm.cfg.TokenThreshold {
			messages = compress.AutoCompact(messages, tm.client, tm.cfg.TranscriptDir)
			reinjectIdentity() // 压缩成 1 条 user 后立即补回身份，降低角色漂移
		}
	}

	for {
		// ---- 工作阶段（最多 50 轮）----
		for i := 0; i < teammateWorkRounds; i++ {
			select {
			case <-ctx.Done():
				return // 优雅关闭
			default:
			}
			maybeCompress()

			// 读收件箱：shutdown_request 直接退出，其余作为 user 消息注入
			for _, msg := range tm.readInbox(name) {
				if msg["type"] == "shutdown_request" {
					return
				}
				b, _ := json.Marshal(msg)
				messages = append(messages, map[string]interface{}{"role": "user", "content": string(b)})
			}

			resp, err := tm.client.CallAPI(messages, &llm.CallOptions{System: sysPrompt, Tools: toolSchemas, MaxTokens: 8000})
			if err != nil {
				return // LLM 出错，结束队友
			}
			messages = append(messages, map[string]interface{}{"role": "assistant", "content": resp.Content})
			if resp.StopReason != "tool_use" {
				break
			}

			results := []map[string]interface{}{}
			idleRequested := false
			callIndex := 0
			for _, block := range resp.Content {
				if block.Type != "tool_use" {
					continue
				}
				input := block.Input
				pre := hook.FireHook(hook.PreToolUse, hook.HookContext{
					AgentRole: name, CWD: tm.cfg.WorkDir, ToolName: block.Name, ToolInput: input,
					Round: i + 1, CallIndex: callIndex,
				})
				if pre.UpdatedInput != nil {
					input = pre.UpdatedInput
				}
				if pre.Blocked {
					results = append(results, map[string]interface{}{
						"type": "tool_result", "tool_use_id": block.ID, "content": "Blocked by hook: " + pre.BlockReason,
					})
					callIndex++
					continue
				}
				for _, msg := range pre.Messages {
					results = append(results, map[string]interface{}{"type": "text", "text": msg})
				}

				start := time.Now()
				result, idle := tm.execTeammateTool(d, name, block.Name, input)
				if idle {
					idleRequested = true
				}
				content := result.ToLLMFormat()
				results = append(results, map[string]interface{}{
					"type": "tool_result", "tool_use_id": block.ID, "content": content,
				})
				post := hook.FireHook(hook.PostToolUse, hook.HookContext{
					AgentRole: name, CWD: tm.cfg.WorkDir, ToolName: block.Name, ToolInput: input,
					Round: i + 1, CallIndex: callIndex,
					ToolOutputText: hook.StringifyToolOutput(content), ToolOutputStatus: hook.ExtractToolStatus(result),
					DurationMS: time.Since(start).Milliseconds(),
				})
				for _, msg := range post.Messages {
					results = append(results, map[string]interface{}{"type": "text", "text": msg})
				}
				callIndex++
			}
			messages = append(messages, map[string]interface{}{"role": "user", "content": results})
			if idleRequested {
				break
			}
		}

		// ---- 空闲阶段（自动任务认领）----
		tm.setStatus(name, "idle")
		poll := tm.cfg.PollInterval
		if poll < 1 {
			poll = 1
		}
		ticks := tm.cfg.IdleTimeout / poll
		resume := false
		for t := 0; t < ticks && !resume; t++ {
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Duration(poll) * time.Second):
			}

			// 收件箱优先
			inbox := tm.readInbox(name)
			if len(inbox) > 0 {
				for _, msg := range inbox {
					if msg["type"] == "shutdown_request" {
						return
					}
					b, _ := json.Marshal(msg)
					messages = append(messages, map[string]interface{}{"role": "user", "content": string(b)})
				}
				resume = true
				break
			}

			// 自动认领：原子 TryClaim，多个空闲队友抢同一任务只有一个成功
			claimable, _ := tm.store.FindClaimable()
			if len(claimable) > 0 {
				task := claimable[0]
				if ok, _ := tm.store.TryClaim(task.ID, name); !ok {
					continue // 被别人抢走，下个 tick 再扫
				}
				if len(messages) <= 3 {
					reinjectIdentity()
				}
				desc := ""
				if task.Description != "" {
					desc = "\n" + task.Description
				}
				messages = append(messages,
					map[string]interface{}{"role": "user", "content": fmt.Sprintf("<auto-claimed>Task #%d: %s%s</auto-claimed>", task.ID, task.Subject, desc)},
					map[string]interface{}{"role": "assistant", "content": fmt.Sprintf("Claimed task #%d. Working on it.", task.ID)},
				)
				resume = true
				break
			}
		}
		if !resume {
			return // 空闲超时，结束（defer 置 shutdown）
		}
		tm.setStatus(name, "working")
	}
}

// readInbox 读队友收件箱（出错返回空）。
func (tm *TeammateManager) readInbox(name string) []map[string]interface{} {
	msgs, err := tm.store.ReadInbox(name)
	if err != nil {
		return nil
	}
	return msgs
}

// execTeammateTool 执行队友的一个工具调用，返回 (ToolResult, 是否请求 idle)。
// idle/claim_task/send_message 是队友特定语义（owner/sender 都是队友自己），其余走 Dispatcher。
func (tm *TeammateManager) execTeammateTool(d *tools.Dispatcher, selfName, toolName string, input map[string]interface{}) (out *loopctl.ToolResult, idle bool) {
	defer func() {
		if r := recover(); r != nil {
			out = &loopctl.ToolResult{Content: fmt.Sprintf("Tool %s failed: %v", toolName, r), Error: true}
		}
	}()
	switch toolName {
	case "idle":
		return &loopctl.ToolResult{Content: "Entering idle phase.", Done: true}, true
	case "claim_task":
		tid, _ := input["task_id"].(float64)
		res, _ := tm.store.Claim(int64(tid), selfName) // owner = 队友名（非 lead）
		return &loopctl.ToolResult{Content: res, Changed: true, Done: true}, false
	case "send_message":
		to, _ := input["to"].(string)
		c, _ := input["content"].(string)
		res, _ := tm.store.Send(selfName, to, c, "message", nil)
		return &loopctl.ToolResult{Content: res, Changed: true, Done: true}, false
	default:
		h := d.Handler(toolName)
		if h == nil {
			return &loopctl.ToolResult{Content: "Unknown tool: " + toolName, Done: true, Error: true}, false
		}
		return h.Run(input), false
	}
}

// teammateDispatcher 构造队友的 base/git/ssh 工具子集（CoreTools 精确白名单，
// 对齐 Python：git 给 read 全集 + add/commit/branch_create，不给 stash/checkout）。
func teammateDispatcher(workDir string) *tools.Dispatcher {
	core := []string{
		"bash", "read_file", "write_file", "edit_file",
		"ssh_exec", "ssh_list_hosts",
		"git_status", "git_current_branch", "git_diff", "git_log", "git_show", "git_blame",
		"git_branch_list", "git_remote_list", "git_tag_list",
		"git_add", "git_commit", "git_branch_create",
	}
	d := tools.NewDispatcher(&tools.RoleProfile{CoreTools: core})
	tools.RegisterBaseTools(d, workDir)
	tools.RegisterGitTools(d, workDir)
	tools.RegisterSSHTools(d, workDir)
	return d
}

// teammateToolSchemas = Dispatcher schema + 队友特定工具（send_message/idle/claim_task）。
func teammateToolSchemas(d *tools.Dispatcher) []map[string]interface{} {
	out := d.Schemas()
	out = append(out,
		map[string]interface{}{"name": "send_message", "description": "Send message to a teammate or lead.",
			"input_schema": map[string]interface{}{"type": "object",
				"properties": map[string]interface{}{"to": map[string]interface{}{"type": "string"}, "content": map[string]interface{}{"type": "string"}},
				"required":   []string{"to", "content"}}},
		map[string]interface{}{"name": "idle", "description": "Signal no more work.",
			"input_schema": map[string]interface{}{"type": "object", "properties": map[string]interface{}{}}},
		map[string]interface{}{"name": "claim_task", "description": "Claim task by ID.",
			"input_schema": map[string]interface{}{"type": "object",
				"properties": map[string]interface{}{"task_id": map[string]interface{}{"type": "integer"}},
				"required":   []string{"task_id"}}},
	)
	return out
}
