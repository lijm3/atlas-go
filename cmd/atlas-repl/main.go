// 命令 atlas-repl 是 atlas 的命令行 REPL 入口（对标 Python 版 main.py）。
// P3 阶段接通主循环：装配 store / 角色 / 工具表 / 主 Agent，跑真实多轮对话。
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"atlas"
	"atlas/internal/agent"
	"atlas/internal/compress"
	"atlas/internal/config"
	"atlas/internal/hook"
	"atlas/internal/llm"
	"atlas/internal/managers"
	"atlas/internal/role"
	"atlas/internal/store"
	"atlas/internal/tools"
)

func main() {
	cfg := config.Load()
	if cfg.AuthToken == "" {
		fmt.Fprintln(os.Stderr, "[atlas] 错误：ANTHROPIC_AUTH_TOKEN 未设置（请在仓库根 .env 配置）")
		os.Exit(1)
	}

	// 初始化运行时目录
	for _, dir := range []string{cfg.TeamDir, cfg.SkillsDir, cfg.TranscriptDir} {
		os.MkdirAll(dir, 0o755)
	}

	// 持久化
	st, err := store.Open(cfg.DBPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "[atlas] 打开数据库失败: %v\n", err)
		os.Exit(1)
	}
	defer st.Close()

	// 钩子管理器：信任门(.claude/.claude_trusted) + .claude/hooks.json；未配置 / 未受信时
	// 所有事件零开销跳过。注册全局实例后，llm / compress / agent / teammate 跨模块都能经
	// hook.FireHook 触发（此前缺这一步，导致已接的钩子全是 no-op）。
	hookMgr := hook.NewHookManager(cfg.WorkDir, "", false)
	hook.SetCurrentHookManager(hookMgr)
	hook.FireHook(hook.SessionStart, hook.HookContext{AgentRole: "lead", CWD: cfg.WorkDir})

	// 组件
	client := llm.NewClient(cfg)
	todoMgr := tools.NewTodoManager()
	skillLoader := tools.NewSkillLoader(cfg.SkillsDir)

	// 角色（MVP 仅 coding；失败回退 no-role）。优先磁盘 WORKDIR/roles/（开发模式，改 role.yml
	// 即时生效）；该目录不存在时回退编译期 //go:embed 的 RolesFS（单 exe 自包含，对齐 Python
	// role_registry 的 _MEIPASS 分支）。
	var roleProfile *tools.RoleProfile
	var sysPrompt string
	var reg *role.Registry
	var regErr error
	rolesDir := filepath.Join(cfg.WorkDir, "roles")
	if _, statErr := os.Stat(rolesDir); statErr == nil {
		reg, regErr = role.LoadRegistry(rolesDir)
	} else if sub, subErr := fs.Sub(atlas.RolesFS, "roles"); subErr == nil {
		reg, regErr = role.LoadRegistryFS(sub)
		if regErr == nil {
			fmt.Println("[atlas] 磁盘无 roles/，已回退编译期内嵌角色")
		}
	} else {
		regErr = subErr
	}
	if regErr == nil && reg != nil {
		if p, perr := reg.Get("coding"); perr == nil {
			roleProfile = p.ToolsProfile()
			sysPrompt = p.RenderSystemPrompt(cfg.WorkDir, skillLoader.Descriptions(), agent.LoopGuardTail(cfg))
			fmt.Printf("[atlas] 已加载角色: %s (%s) — workspace=%s\n", p.Name, p.DisplayName, cfg.WorkDir)
		}
	}
	if sysPrompt == "" {
		fmt.Println("[atlas] 警告: 未加载 coding 角色，回退全工具开放模式")
		sysPrompt = "You are a coding agent at " + cfg.WorkDir + ". Use tools to solve tasks." + agent.LoopGuardTail(cfg)
	}

	// 工具表
	d := tools.NewDispatcher(roleProfile)
	// bgMgr 需在 RegisterSSHTools 之前创建：ssh 把它作为 BackgroundSSHRunner 注入，
	// 才能注册 background_ssh_exec（否则该工具不存在，role.yml 的 enable_ssh 放行也是空挂）。
	bgMgr := managers.NewBackgroundManager(cfg.WorkDir)
	tools.RegisterBaseTools(d, cfg.WorkDir)
	tools.RegisterGitTools(d, cfg.WorkDir)
	tools.RegisterSSHTools(d, cfg.WorkDir, bgMgr)
	tools.RegisterTaskTools(d, st)
	tools.RegisterTodoTool(d, todoMgr)
	tools.RegisterSkillTool(d, skillLoader)
	tools.RegisterCompressTool(d)
	tools.RegisterTaskSubagentTool(d, func(prompt, at string) string {
		return agent.RunSubagent(prompt, at, cfg.WorkDir, client, cfg)
	})
	tools.RegisterBackgroundTools(d, bgMgr)
	teamMgr := managers.NewTeammateManager(st, client, cfg)
	tools.RegisterTeammateTools(d, teamMgr, st)

	mainAgent := agent.NewMainAgent(client, d, sysPrompt, st, todoMgr, cfg.TranscriptDir, cfg, bgMgr)

	fmt.Println("atlas-go REPL（Go 全量迁移 · P3）")
	fmt.Printf("  模型: %s  |  工具: %d 个  |  输入 /help 查看命令\n", cfg.ModelName, len(d.Schemas()))

	var history []map[string]interface{}
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024) // 支持较长输入行

replLoop:
	for {
		fmt.Print("\033[36m >> \033[0m")
		if !scanner.Scan() {
			break
		}
		query := strings.TrimSpace(scanner.Text())
		switch strings.ToLower(query) {
		case "q", "exit", "":
			fmt.Println("再见。")
			break replLoop
		}

		// 斜杠命令（在 REPL 处理，非 LLM 工具）
		if handleSlash(query, st, d, teamMgr, client, cfg, &history) {
			continue
		}

		// UserPromptSubmit 钩子：可阻断该轮 / 可前置注入文本（对齐 Python main.py）。
		up := hook.FireHook(hook.UserPromptSubmit, hook.HookContext{
			AgentRole: "lead", CWD: cfg.WorkDir, UserPrompt: query,
		})
		if up.Blocked {
			reason := up.BlockReason
			if reason == "" {
				reason = "Blocked by hook"
			}
			fmt.Printf("[Hook 阻断] %s\n", reason)
			continue
		}
		content := query
		if len(up.Messages) > 0 {
			var b strings.Builder
			for _, m := range up.Messages {
				b.WriteString("[Hook] ")
				b.WriteString(m)
				b.WriteString("\n")
			}
			content = b.String() + query
		}

		history = append(history, map[string]interface{}{"role": "user", "content": content})
		history = mainAgent.AgentLoop(history)

		last := history[len(history)-1]
		outcome := ""
		if last["role"] == "assistant" {
			outcome = assistantText(last["content"])
			printAssistantText(last["content"])
		}
		// Stop 钩子：lead 完成一轮响应（observable，不阻断）。
		hook.FireHook(hook.Stop, hook.HookContext{AgentRole: "lead", CWD: cfg.WorkDir, Outcome: outcome})
		fmt.Println()
	}

	// 退出 REPL → SessionEnd（HookManager 内对该事件用 1.5s 硬超时，避免拖慢退出）。
	hook.FireHook(hook.SessionEnd, hook.HookContext{AgentRole: "lead", CWD: cfg.WorkDir})
}

// handleSlash 处理斜杠命令，返回 true 表示已消费（不进对话）。
func handleSlash(query string, st *store.Store, d *tools.Dispatcher, teamMgr *managers.TeammateManager,
	client *llm.Client, cfg *config.Config, history *[]map[string]interface{}) bool {
	switch query {
	case "/tasks":
		out, _ := st.ListAll()
		fmt.Println(out)
	case "/inbox":
		inbox, _ := st.ReadInbox("lead")
		b, _ := json.MarshalIndent(inbox, "", "  ")
		fmt.Println(string(b))
	case "/team":
		fmt.Println(teamMgr.List())
	case "/role":
		fmt.Printf("[role] %d 个工具可用\n", len(d.Schemas()))
	case "/compact":
		if len(*history) > 0 {
			*history = compress.AutoCompact(*history, client, cfg.TranscriptDir)
			fmt.Println("[已手动压缩]")
		}
	case "/help":
		fmt.Println("命令:")
		fmt.Println("  /tasks  - 列出所有任务")
		fmt.Println("  /inbox  - 查看并清空 lead 收件箱")
		fmt.Println("  /team   - 列出所有队友")
		fmt.Println("  /role   - 显示可用工具数")
		fmt.Println("  /compact- 手动压缩上下文")
		fmt.Println("  /help   - 显示帮助")
		fmt.Println("  q/exit  - 退出")
	default:
		return false // 非斜杠命令
	}
	return true
}

// assistantText 抽取 assistant 消息里所有 text，按 "\n" 拼成 Stop 钩子的 outcome
// （对齐 Python main.py 的 "\n".join(...)）。
func assistantText(content interface{}) string {
	var sb strings.Builder
	appendText := func(t string) {
		if sb.Len() > 0 {
			sb.WriteString("\n")
		}
		sb.WriteString(t)
	}
	switch c := content.(type) {
	case []llm.ContentBlock:
		for _, b := range c {
			if b.Type == "text" {
				appendText(b.Text)
			}
		}
	case []interface{}:
		for _, item := range c {
			if m, ok := item.(map[string]interface{}); ok && m["type"] == "text" {
				if t, ok := m["text"].(string); ok {
					appendText(t)
				}
			}
		}
	}
	return sb.String()
}

// printAssistantText 打印 assistant 消息里的所有 text（content 可能是 []llm.ContentBlock
// 或空响应兜底构造的 []interface{}）。
func printAssistantText(content interface{}) {
	switch c := content.(type) {
	case []llm.ContentBlock:
		for _, b := range c {
			if b.Type == "text" {
				fmt.Println(b.Text)
			}
		}
	case []interface{}:
		for _, item := range c {
			if m, ok := item.(map[string]interface{}); ok && m["type"] == "text" {
				if t, ok := m["text"].(string); ok {
					fmt.Println(t)
				}
			}
		}
	}
}
