// 命令 atlas-repl 是 atlas 的命令行 REPL 入口（对标 Python 版 main.py）。
// P3 阶段接通主循环：装配 store / 角色 / 工具表 / 主 Agent，跑真实多轮对话。
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"atlas/internal/agent"
	"atlas/internal/compress"
	"atlas/internal/config"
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

	// 组件
	client := llm.NewClient(cfg)
	todoMgr := tools.NewTodoManager()
	skillLoader := tools.NewSkillLoader(cfg.SkillsDir)

	// 角色（MVP 仅 coding；失败回退 no-role）
	var roleProfile *tools.RoleProfile
	var sysPrompt string
	reg, regErr := role.LoadRegistry(filepath.Join(cfg.WorkDir, "roles"))
	if regErr == nil {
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
	tools.RegisterBaseTools(d, cfg.WorkDir)
	tools.RegisterGitTools(d, cfg.WorkDir)
	tools.RegisterSSHTools(d, cfg.WorkDir)
	tools.RegisterTaskTools(d, st)
	tools.RegisterTodoTool(d, todoMgr)
	tools.RegisterSkillTool(d, skillLoader)
	tools.RegisterCompressTool(d)
	tools.RegisterTaskSubagentTool(d, func(prompt, at string) string {
		return agent.RunSubagent(prompt, at, cfg.WorkDir, client, cfg)
	})
	bgMgr := managers.NewBackgroundManager(cfg.WorkDir)
	tools.RegisterBackgroundTools(d, bgMgr)
	teamMgr := managers.NewTeammateManager(st, client, cfg)
	tools.RegisterTeammateTools(d, teamMgr, st)

	mainAgent := agent.NewMainAgent(client, d, sysPrompt, st, todoMgr, cfg.TranscriptDir, cfg, bgMgr)

	fmt.Println("atlas-go REPL（Go 全量迁移 · P3）")
	fmt.Printf("  模型: %s  |  工具: %d 个  |  输入 /help 查看命令\n", cfg.ModelName, len(d.Schemas()))

	var history []map[string]interface{}
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024) // 支持较长输入行

	for {
		fmt.Print("\033[36m >> \033[0m")
		if !scanner.Scan() {
			break
		}
		query := strings.TrimSpace(scanner.Text())
		switch strings.ToLower(query) {
		case "q", "exit", "":
			fmt.Println("再见。")
			return
		}

		// 斜杠命令（在 REPL 处理，非 LLM 工具）
		if handleSlash(query, st, d, teamMgr, client, cfg, &history) {
			continue
		}

		history = append(history, map[string]interface{}{"role": "user", "content": query})
		history = mainAgent.AgentLoop(history)

		if last := history[len(history)-1]; last["role"] == "assistant" {
			printAssistantText(last["content"])
		}
		fmt.Println()
	}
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
