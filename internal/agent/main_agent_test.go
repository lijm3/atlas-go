package agent

import (
	"fmt"
	"path/filepath"
	"testing"

	"atlas/internal/config"
	"atlas/internal/llm"
	"atlas/internal/store"
	"atlas/internal/tools"
)

// mockClient 按 fn(call) 返回预设响应，用于隔离测试四道闸门（不打真实 LLM）。
type mockClient struct {
	fn    func(call int) (*llm.Message, error)
	calls int
}

func (m *mockClient) CallAPI(messages []map[string]interface{}, opts *llm.CallOptions) (*llm.Message, error) {
	m.calls++
	return m.fn(m.calls)
}

func textMsg(text string) *llm.Message {
	return &llm.Message{Content: []llm.ContentBlock{{Type: "text", Text: text}}, StopReason: "end_turn"}
}

func toolUseMsg(name string, input map[string]interface{}) *llm.Message {
	return &llm.Message{
		Content:    []llm.ContentBlock{{Type: "tool_use", ID: "t", Name: name, Input: input}},
		StopReason: "tool_use",
	}
}

// newTestAgent 装配一个注入 mock client 的主 Agent，固定四道闸门参数（不受环境影响）。
func newTestAgent(t *testing.T, fn func(call int) (*llm.Message, error)) (*MainAgent, *mockClient) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })

	d := tools.NewDispatcher(nil)
	tools.RegisterTaskTools(d, st)

	cfg := config.Load()
	cfg.MaxAgentRounds = 12
	cfg.MaxToolCalls = 30
	cfg.MaxToolCallsPerRound = 5
	cfg.LoopDetectionWindow = 3
	cfg.LoopDetectionThreshold = 2
	cfg.ProgressWindow = 3
	cfg.ProgressSimilarityThreshold = 0.9
	cfg.WallClockTimeout = 60
	cfg.TokenBudget = 150000
	cfg.TokenThreshold = 100000

	mc := &mockClient{fn: fn}
	a := NewMainAgent(mc, d, "sys", st, tools.NewTodoManager(), t.TempDir(), cfg, nil)
	return a, mc
}

func lastRole(hist []map[string]interface{}) string {
	if len(hist) == 0 {
		return ""
	}
	r, _ := hist[len(hist)-1]["role"].(string)
	return r
}

// 正常一轮回复（无工具）→ 1 次 LLM 调用，末尾 assistant。
func TestAgentLoopNormalReply(t *testing.T) {
	a, mc := newTestAgent(t, func(c int) (*llm.Message, error) { return textMsg("hello"), nil })
	hist := a.AgentLoop([]map[string]interface{}{{"role": "user", "content": "hi"}})
	if mc.calls != 1 {
		t.Errorf("正常回复应 1 次 LLM 调用，得到 %d", mc.calls)
	}
	if lastRole(hist) != "assistant" {
		t.Error("末尾应为 assistant")
	}
}

// 闸门 3：重复调用检测。总返回同 (name,input) → 第 2 轮触发 + forceConclusion = 3 次。
func TestAgentLoopLoopDetection(t *testing.T) {
	a, mc := newTestAgent(t, func(c int) (*llm.Message, error) {
		return toolUseMsg("task_list", map[string]interface{}{}), nil
	})
	hist := a.AgentLoop([]map[string]interface{}{{"role": "user", "content": "go"}})
	if mc.calls != 3 {
		t.Errorf("loop 检测应在第 2 轮触发，加 forceConclusion 共 3 次，得到 %d", mc.calls)
	}
	if lastRole(hist) != "assistant" {
		t.Error("末尾应为 assistant（forceConclusion 收尾）")
	}
}

// 闸门 4：无进展检测。input 每轮不同（避开 loop），结果恒定 → 第 3 轮触发 + forceConclusion = 4 次。
func TestAgentLoopNoProgress(t *testing.T) {
	a, mc := newTestAgent(t, func(c int) (*llm.Message, error) {
		return toolUseMsg("task_list", map[string]interface{}{"x": float64(c)}), nil // x 仅扰动指纹
	})
	a.AgentLoop([]map[string]interface{}{{"role": "user", "content": "go"}})
	if mc.calls != 4 {
		t.Errorf("无进展应在第 3 轮触发，加 forceConclusion 共 4 次，得到 %d", mc.calls)
	}
}

// 闸门 1：MaxAgentRounds。禁用 progress（阈值设 >1 永不触发），每轮结果各异避开判定。
func TestAgentLoopMaxRounds(t *testing.T) {
	a, mc := newTestAgent(t, func(c int) (*llm.Message, error) {
		return toolUseMsg("task_create", map[string]interface{}{"subject": fmt.Sprintf("t%d", c)}), nil
	})
	a.cfg.ProgressSimilarityThreshold = 2.0 // 隔离 max_rounds 闸门
	a.AgentLoop([]map[string]interface{}{{"role": "user", "content": "go"}})
	// 轮 1..12 各 1 次，轮 13 越限触发 forceConclusion（再 1 次）= 13
	if mc.calls != 13 {
		t.Errorf("MaxAgentRounds=12 应在第 13 轮触发，共 13 次 LLM 调用，得到 %d", mc.calls)
	}
}

// 闸门 1c：每轮工具数上限。第 1 轮 6>5 → forceConclusion = 2 次。
func TestAgentLoopPerRoundCap(t *testing.T) {
	a, mc := newTestAgent(t, func(c int) (*llm.Message, error) {
		blocks := make([]llm.ContentBlock, 0, 6)
		for i := 0; i < 6; i++ {
			blocks = append(blocks, llm.ContentBlock{Type: "tool_use", ID: fmt.Sprint(i), Name: "task_list", Input: map[string]interface{}{}})
		}
		return &llm.Message{Content: blocks, StopReason: "tool_use"}, nil
	})
	a.AgentLoop([]map[string]interface{}{{"role": "user", "content": "go"}})
	if mc.calls != 2 {
		t.Errorf("每轮工具数上限(5) 应在第 1 轮触发，加 forceConclusion 共 2 次，得到 %d", mc.calls)
	}
}

// guardMetric 分类（对拍 Python tests/test_hook_manager.py::test_classify_guard_reason）。
func TestGuardMetric(t *testing.T) {
	cases := []struct{ reason, want string }{
		{"Maximum rounds reached (12)", "max_rounds"},
		{"Maximum tool calls reached (30)", "max_tool_calls"},
		{"Too many tool calls in one round (6 > 5)", "tool_calls_per_round"},
		{"Wall-clock timeout (61.0s > 60s)", "wall_clock"},
		{"Token budget exceeded (200000 > 150000)", "token_budget"},
		{"Loop detected: bash", "loop_detected"},
		{"No progress detected in recent rounds", "no_progress"},
		{"Something else", "other"},
	}
	for _, c := range cases {
		if got := guardMetric(c.reason); got != c.want {
			t.Errorf("guardMetric(%q) = %q, 期望 %q", c.reason, got, c.want)
		}
	}
}

// subagent 两种模式都应放行 read_image（对齐 Python subagent：Explore 只读 + general 读写都给）。
func TestSubagentDispatcherHasReadImage(t *testing.T) {
	wd := t.TempDir()
	for _, gp := range []bool{false, true} {
		d := subagentDispatcher(wd, gp)
		if d.Handler("read_image") == nil {
			t.Errorf("subagentDispatcher(generalPurpose=%v) 应放行 read_image", gp)
		}
	}
}
