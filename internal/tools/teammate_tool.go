package tools

import (
	"encoding/json"

	"atlas/internal/loopctl"
	"atlas/internal/store"
)

// TeammateController 抽象队友管理（managers.TeammateManager 满足）。用接口注入，
// 避免 tools→managers 循环依赖（managers 已 import tools）。
type TeammateController interface {
	Spawn(name, role, prompt string) string
	List() string
	MemberNames() []string
}

// RegisterTeammateTools 注册 lead 侧的队友管理工具（对标 Python ToolDispatcher 的
// spawn_teammate / list_teammates / send_message / read_inbox / broadcast / shutdown_request）。
// 这些工具走 RoleProfile.EnableTeammates 开关；sender/owner 固定为 "lead"。
func RegisterTeammateTools(d *Dispatcher, ctrl TeammateController, st *store.Store) {
	d.Register(&funcTool{
		name: "spawn_teammate",
		schema: schema("spawn_teammate", "Spawn a persistent autonomous teammate.",
			map[string]interface{}{"name": strProp(), "role": strProp(), "prompt": strProp()}, "name", "role", "prompt"),
		run: func(in map[string]interface{}) *loopctl.ToolResult {
			name, _ := in["name"].(string)
			role, _ := in["role"].(string)
			prompt, _ := in["prompt"].(string)
			return &loopctl.ToolResult{Content: ctrl.Spawn(name, role, prompt), Changed: true, Done: true}
		},
	})
	d.Register(&funcTool{
		name:   "list_teammates",
		schema: schema("list_teammates", "List all teammates.", map[string]interface{}{}),
		run: func(in map[string]interface{}) *loopctl.ToolResult {
			return &loopctl.ToolResult{Content: ctrl.List(), Changed: false, Done: true}
		},
	})
	d.Register(&funcTool{
		name: "send_message",
		schema: schema("send_message", "Send a message to a teammate.",
			map[string]interface{}{"to": strProp(), "content": strProp(),
				"msg_type": map[string]interface{}{"type": "string"}}, "to", "content"),
		run: func(in map[string]interface{}) *loopctl.ToolResult {
			to, _ := in["to"].(string)
			content, _ := in["content"].(string)
			msgType, _ := in["msg_type"].(string)
			out, err := st.Send("lead", to, content, msgType, nil)
			if err != nil {
				return errResult("错误: %v", err)
			}
			return &loopctl.ToolResult{Content: out, Changed: true, Done: true}
		},
	})
	d.Register(&funcTool{
		name:   "read_inbox",
		schema: schema("read_inbox", "Read and clear lead's inbox.", map[string]interface{}{}),
		run: func(in map[string]interface{}) *loopctl.ToolResult {
			inbox, err := st.ReadInbox("lead")
			if err != nil {
				return errResult("错误: %v", err)
			}
			b, _ := json.MarshalIndent(inbox, "", "  ")
			return &loopctl.ToolResult{Content: string(b), Changed: false, Done: true}
		},
	})
	d.Register(&funcTool{
		name: "broadcast",
		schema: schema("broadcast", "Broadcast a message to all teammates.",
			map[string]interface{}{"content": strProp()}, "content"),
		run: func(in map[string]interface{}) *loopctl.ToolResult {
			content, _ := in["content"].(string)
			out, err := st.Broadcast("lead", content, ctrl.MemberNames())
			if err != nil {
				return errResult("错误: %v", err)
			}
			return &loopctl.ToolResult{Content: out, Changed: true, Done: true}
		},
	})
	d.Register(&funcTool{
		name: "shutdown_request",
		schema: schema("shutdown_request", "Request a teammate to shut down.",
			map[string]interface{}{"to": strProp()}, "to"),
		run: func(in map[string]interface{}) *loopctl.ToolResult {
			to, _ := in["to"].(string)
			out, err := st.Send("lead", to, "shutdown", "shutdown_request", nil)
			if err != nil {
				return errResult("错误: %v", err)
			}
			return &loopctl.ToolResult{Content: out, Changed: true, Done: true}
		},
	})
	d.Register(&funcTool{
		name:   "idle",
		schema: schema("idle", "Enter idle state.", map[string]interface{}{}),
		run: func(in map[string]interface{}) *loopctl.ToolResult {
			return &loopctl.ToolResult{Content: "Lead does not idle.", Changed: false, Done: true}
		},
	})
}
