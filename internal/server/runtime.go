// Package server 是桌面壳的 HTTP/SSE 后端（对标 Python atlas/api/）。
// 复用 atlas-go 已有的 managers / store / dispatcher / 主循环，套一层同源 HTTP API +
// SSE 事件流，供 webview 加载的前端（frontend/dist，零改）调用。
package server

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	rootassets "atlas"
	"atlas/internal/agent"
	"atlas/internal/config"
	"atlas/internal/hook"
	"atlas/internal/llm"
	"atlas/internal/managers"
	"atlas/internal/role"
	"atlas/internal/store"
	"atlas/internal/tools"
)

// Runtime 是进程内共享的管理器集合 + 角色（对标 Python AtlasRuntime）。
// managers / store / dispatcher 在所有会话间共享（磁盘状态单一）；每个会话各自构造一个
// MainAgent（独立 history），但复用这里的依赖。
type Runtime struct {
	Cfg        *config.Config
	Store      *store.Store
	Client     *llm.Client
	Dispatcher *tools.Dispatcher
	TodoMgr    *tools.TodoManager
	BgMgr      *managers.BackgroundManager
	TeamMgr    *managers.TeammateManager
	HookMgr    *hook.HookManager
	Registry   *role.Registry
	Role       *role.Profile
	SysPrompt  string
	// RenderSysPromptFor 用给定 workspace 作 workdir 重渲染 coding 角色的 system prompt
	// （对齐 Python _effective_system_prompt 的 workspace 覆盖）；注入给每个会话的 MainAgent。
	RenderSysPromptFor func(workspace string) string
}

// NewRuntime 装配共享运行时（装配顺序对齐 cmd/atlas-repl/main.go）。
func NewRuntime(cfg *config.Config) (*Runtime, error) {
	st, err := store.Open(cfg.DBPath)
	if err != nil {
		return nil, fmt.Errorf("打开数据库失败: %w", err)
	}

	client := llm.NewClient(cfg)
	todoMgr := tools.NewTodoManager()
	skillLoader := tools.NewSkillLoader(cfg.SkillsDir)

	hookMgr := hook.NewHookManager(cfg.WorkDir, "", false)
	hook.SetCurrentHookManager(hookMgr)
	hook.FireHook(hook.SessionStart, hook.HookContext{AgentRole: "lead", CWD: cfg.WorkDir})

	// 角色：磁盘 roles/ 优先，否则回退编译期内嵌 RolesFS（对齐 atlas-repl 与 Python _MEIPASS）
	reg, sysPrompt, profile := loadRole(cfg, skillLoader)
	var roleProfile *tools.RoleProfile
	if profile != nil {
		roleProfile = profile.ToolsProfile()
	}

	// 工具表（注册顺序对齐 atlas-repl；bgMgr 先于 RegisterSSHTools 创建以便注入 background_ssh_exec）
	d := tools.NewDispatcher(roleProfile)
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

	// workspace 覆盖渲染器：用 ws 作 workdir 重渲染 system prompt（对齐 Python
	// _effective_system_prompt）；与 loadRole 的固定 prompt 同一套回退逻辑。
	renderFor := func(ws string) string {
		if profile != nil {
			return profile.RenderSystemPrompt(ws, skillLoader.Descriptions(), agent.LoopGuardTail(cfg))
		}
		return "You are a coding agent at " + ws + ". Use tools to solve tasks." + agent.LoopGuardTail(cfg)
	}

	return &Runtime{
		Cfg: cfg, Store: st, Client: client, Dispatcher: d, TodoMgr: todoMgr,
		BgMgr: bgMgr, TeamMgr: teamMgr, HookMgr: hookMgr,
		Registry: reg, Role: profile, SysPrompt: sysPrompt,
		RenderSysPromptFor: renderFor,
	}, nil
}

// loadRole 复刻 atlas-repl 的角色加载：磁盘 WORKDIR/roles 优先、否则 embed 回退，
// 渲染 coding 角色的 system prompt。失败回退全工具开放模式。
func loadRole(cfg *config.Config, skillLoader *tools.SkillLoader) (*role.Registry, string, *role.Profile) {
	var reg *role.Registry
	rolesDir := filepath.Join(cfg.WorkDir, "roles")
	if _, statErr := os.Stat(rolesDir); statErr == nil {
		reg, _ = role.LoadRegistry(rolesDir)
	} else if sub, subErr := fs.Sub(rootassets.RolesFS, "roles"); subErr == nil {
		reg, _ = role.LoadRegistryFS(sub)
	}
	if reg != nil {
		if p, perr := reg.Get("coding"); perr == nil {
			sys := p.RenderSystemPrompt(cfg.WorkDir, skillLoader.Descriptions(), agent.LoopGuardTail(cfg))
			return reg, sys, p
		}
	}
	return reg, "You are a coding agent at " + cfg.WorkDir + ". Use tools to solve tasks." + agent.LoopGuardTail(cfg), nil
}

// NewSessionAgent 为一个会话构造 MainAgent（共享 dispatcher/managers，独立 history）。
// overrides 共享 ChatSession.Overrides 引用（PATCH llm 直接 mutate 即下一轮 CallAPI 生效）。
func (rt *Runtime) NewSessionAgent(overrides map[string]interface{}) *agent.MainAgent {
	ag := agent.NewMainAgent(rt.Client, rt.Dispatcher, rt.SysPrompt, rt.Store, rt.TodoMgr, rt.Cfg.TranscriptDir, rt.Cfg, rt.BgMgr)
	ag.SessionOverrides = overrides
	ag.SystemPromptFor = rt.RenderSysPromptFor
	return ag
}
