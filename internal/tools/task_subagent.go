package tools

import "atlas/internal/loopctl"

// SubagentRunner 是子 Agent 执行器签名。由 agent 包注入，避免 tools→agent 循环依赖
// （agent 包 import tools 用 Dispatcher；tools 不能反向 import agent）。
type SubagentRunner func(prompt, agentType string) string

// RegisterTaskSubagentTool 注册 task 工具（派 Explore / general-purpose 子 Agent）。
// runner 由 agent 包在装配时注入（对标 Python "task": run_subagent）。
func RegisterTaskSubagentTool(d *Dispatcher, runner SubagentRunner) {
	d.Register(&funcTool{
		name: "task",
		schema: schema("task", "Spawn a subagent for isolated exploration or work.",
			map[string]interface{}{
				"prompt":     strProp(),
				"agent_type": map[string]interface{}{"type": "string", "enum": []string{"Explore", "general-purpose"}},
			}, "prompt"),
		run: func(in map[string]interface{}) *loopctl.ToolResult {
			prompt, _ := in["prompt"].(string)
			agentType, _ := in["agent_type"].(string)
			if agentType == "" {
				agentType = "Explore" // 对齐 Python kw.get("agent_type", "Explore")
			}
			return &loopctl.ToolResult{Content: runner(prompt, agentType), Changed: true, Done: true}
		},
	})
}
