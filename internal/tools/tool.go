// Package tools 是工具系统（对标 Python tools/）：工具接口 + 注册表 + 角色白名单。
package tools

import (
	"strings"

	"atlas/internal/loopctl"
)

// Tool 是工具接口。Schema() 与 Run() 绑定在同一类型上 —— 从结构上消除 Python
// "get_handler 与 get_tools 必须手动同步" 的漏改风险（方案 §4.4）。
type Tool interface {
	Name() string
	Schema() map[string]interface{} // Anthropic tool 定义：{name, description, input_schema}
	Run(input map[string]interface{}) *loopctl.ToolResult
}

// RoleProfile 是角色白名单配置（对应 Python core/role_registry.RoleProfile 的工具相关字段）。
// 完整角色子系统在后续 Phase 迁到 internal/role；这里先放工具白名单需要的部分。
type RoleProfile struct {
	CoreTools       []string // 留空 = Tier1 全开；非空 = 按显式列表
	RolePack        []string // Tier2 角色专属工具
	EnableGit       bool
	EnableSSH       bool
	EnableSubagent  bool
	EnableTeammates bool
}

// tier1ToolNames：core_tools 留空时视为"Tier1 全开"的工具集（对应 Python TIER1_TOOL_NAMES）。
var tier1ToolNames = map[string]bool{
	"bash": true, "read_file": true, "write_file": true, "edit_file": true, "read_image": true,
	"TodoWrite": true, "compress": true, "load_skill": true,
	"task_create": true, "task_get": true, "task_update": true, "task_list": true,
	"background_run": true, "check_background": true,
}

// teammateToolNames：teammate 类工具集（走 EnableTeammates 开关，对应 Python _TEAMMATE_TOOL_NAMES）。
var teammateToolNames = map[string]bool{
	"spawn_teammate": true, "list_teammates": true, "send_message": true,
	"read_inbox": true, "broadcast": true, "shutdown_request": true,
	"idle": true, "claim_task": true,
}

// Dispatcher 是工具注册表（对应 Python ToolDispatcher）。role=nil 时全开（gena 兼容行为）。
type Dispatcher struct {
	tools map[string]Tool
	order []string // 保持注册顺序，使 Schemas() 输出稳定
	role  *RoleProfile
}

// NewDispatcher 构造分发器。role 传 nil 表示全开。
func NewDispatcher(role *RoleProfile) *Dispatcher {
	return &Dispatcher{tools: map[string]Tool{}, role: role}
}

// Register 注册一个工具（重复名覆盖，但顺序只记一次）。
func (d *Dispatcher) Register(t Tool) {
	name := t.Name()
	if _, ok := d.tools[name]; !ok {
		d.order = append(d.order, name)
	}
	d.tools[name] = t
}

// Handler 返回工具实例（含角色白名单判定）。不存在或被白名单禁止时返回 nil
// （对应 Python get_handler 返回 None）。
func (d *Dispatcher) Handler(name string) Tool {
	if d.role != nil && !d.isAllowed(name) {
		return nil
	}
	return d.tools[name]
}

// Schemas 返回提供给 LLM 的工具定义（已按角色白名单过滤），保持注册顺序
// （对应 Python get_tools）。
func (d *Dispatcher) Schemas() []map[string]interface{} {
	out := make([]map[string]interface{}, 0, len(d.order))
	for _, name := range d.order {
		if d.role != nil && !d.isAllowed(name) {
			continue
		}
		out = append(out, d.tools[name].Schema())
	}
	return out
}

// isAllowed 复刻 Python ToolDispatcher._is_allowed 的三层规则。
func (d *Dispatcher) isAllowed(name string) bool {
	role := d.role
	if role == nil {
		return true // 防御性兜底；调用方通常已判过 nil
	}
	// 1. core_tools 留空 = Tier1 全开；非空 = 按显式列表
	if len(role.CoreTools) > 0 {
		if contains(role.CoreTools, name) {
			return true
		}
	} else if tier1ToolNames[name] {
		return true
	}
	// 2. Tier2（角色专属）
	if contains(role.RolePack, name) {
		return true
	}
	// 3. 按前缀 / 名字的类别开关
	if strings.HasPrefix(name, "git_") && role.EnableGit {
		return true
	}
	if (strings.HasPrefix(name, "ssh_") || name == "background_ssh_exec") && role.EnableSSH {
		return true
	}
	if name == "task" && role.EnableSubagent {
		return true
	}
	if teammateToolNames[name] {
		return role.EnableTeammates
	}
	return false
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
