// 对拍测试：与 Python utils/loop_control.py 逐用例对齐。
//
//   - 行为用例：1:1 搬运 tests/test_loop_control.py 的 13 个断言；
//   - 指纹用例：黄金值取自 Python 真实 LoopDetector.fingerprint 输出，
//     做【字节级】对拍（方案 §5.3 / §5.5）。
//
// 输入统一经 json.Unmarshal 构造，模拟真实 LLM tool_use input 的反序列化
// 路径（数字 → float64），确保验证的是真实运行路径。
package loopctl

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func mustInput(t *testing.T, raw string) map[string]interface{} {
	t.Helper()
	var m map[string]interface{}
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		t.Fatalf("反序列化输入失败 %q: %v", raw, err)
	}
	return m
}

func assertTrue(t *testing.T, v bool) {
	t.Helper()
	if !v {
		t.Error("期望 true，得到 false")
	}
}

func assertFalse(t *testing.T, v bool) {
	t.Helper()
	if v {
		t.Error("期望 false，得到 true")
	}
}

// === PyDumps 字节级对拍（地基，黄金串来自 Python json.dumps）===

func TestPyDumpsGolden(t *testing.T) {
	cases := []struct {
		raw  string
		want string
	}{
		{`{"command":"ls"}`, `{"command": "ls"}`},
		{`{"prompt":"研究 x","items":[1,2,3],"flag":true,"n":3,"ratio":2.5}`,
			`{"flag": true, "items": [1, 2, 3], "n": 3, "prompt": "研究 x", "ratio": 2.5}`},
		{`{"b":1,"a":2,"c":null}`, `{"a": 2, "b": 1, "c": null}`},
		{`{"z":{"y":2,"x":1},"a":[3,{"k":"v"}]}`, `{"a": [3, {"k": "v"}], "z": {"x": 1, "y": 2}}`},
		{`{"s":"a\"b\\c\nd\te<f>&g"}`, `{"s": "a\"b\\c\nd\te<f>&g"}`},
	}
	for _, c := range cases {
		var m map[string]interface{}
		if err := json.Unmarshal([]byte(c.raw), &m); err != nil {
			t.Fatalf("反序列化 %q 失败: %v", c.raw, err)
		}
		if got := PyDumps(m); got != c.want {
			t.Errorf("PyDumps(%s)\n  得到 %q\n  期望 %q", c.raw, got, c.want)
		}
	}
}

// === 指纹字节级对拍（黄金 md5[:16] 来自 Python 真实输出）===

func TestFingerprintGolden(t *testing.T) {
	d := NewLoopDetector(3, 2)
	cases := []struct {
		name, toolName, rawInput, wantFP string
	}{
		{"基础", "bash", `{"command":"ls"}`, "568c52e070666028"},
		{"strip空白同指纹", "bash", `{"command":"  ls  "}`, "568c52e070666028"},
		{"忽略timestamp同指纹", "bash", `{"command":"ls","timestamp":1.0}`, "568c52e070666028"},
		{"路径", "read_file", `{"path":"a.py"}`, "9e3dc59bb241e603"},
		{"混合类型+中文", "task", `{"prompt":"研究 x","items":[1,2,3],"flag":true,"n":3,"ratio":2.5}`, "082498d89446049e"},
		{"键排序+null", "t", `{"b":1,"a":2,"c":null}`, "414d2977cb3fcc0d"},
		{"嵌套", "nested", `{"z":{"y":2,"x":1},"a":[3,{"k":"v"}]}`, "33b0c31cf18a4e0e"},
		{"转义字符", "esc", `{"s":"a\"b\\c\nd\te<f>&g"}`, "96ff33a882f1334b"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := d.Fingerprint(c.toolName, mustInput(t, c.rawInput))
			if got != c.wantFP {
				t.Errorf("Fingerprint(%q, %s) = %s, 期望 %s（与 Python 字节不一致！）",
					c.toolName, c.rawInput, got, c.wantFP)
			}
		})
	}
}

// === ToolResult（对应 Python TestToolResult）===

func TestToolResultDefaultChanged(t *testing.T) {
	out, _ := NewToolResult("hello").ToLLMFormat().(string)
	if !strings.Contains(out, "[CHANGED]") || !strings.Contains(out, "hello") {
		t.Errorf("期望含 [CHANGED] 与 hello，得到 %q", out)
	}
}

func TestToolResultNoChange(t *testing.T) {
	r := NewToolResult("same")
	r.Changed = false
	out, _ := r.ToLLMFormat().(string)
	if !strings.Contains(out, "NO_CHANGE") {
		t.Errorf("期望含 NO_CHANGE，得到 %q", out)
	}
}

func TestToolResultDoneChangedCombo(t *testing.T) {
	r := NewToolResult("x")
	r.Done = true // Changed 默认 true
	out, _ := r.ToLLMFormat().(string)
	if !strings.Contains(out, "DONE") || !strings.Contains(out, "CHANGED") {
		t.Errorf("期望含 DONE 与 CHANGED，得到 %q", out)
	}
}

func TestToolResultError(t *testing.T) {
	r := NewToolResult("bad")
	r.Error = true
	r.Changed = false
	out, _ := r.ToLLMFormat().(string)
	if !strings.Contains(out, "ERROR") {
		t.Errorf("期望含 ERROR，得到 %q", out)
	}
	if strings.Contains(out, "NO_CHANGE") {
		t.Errorf("error 状态下不应再标 NO_CHANGE，得到 %q", out)
	}
}

// === LoopDetector（对应 Python TestLoopDetector）===

func TestLoopNoRepeatNoLoop(t *testing.T) {
	d := NewLoopDetector(3, 2)
	assertFalse(t, d.AddCall("bash", mustInput(t, `{"command":"ls"}`)))
	assertFalse(t, d.AddCall("bash", mustInput(t, `{"command":"pwd"}`)))
	assertFalse(t, d.AddCall("read_file", mustInput(t, `{"path":"a.py"}`)))
}

func TestLoopThreshold2FiresOnSecond(t *testing.T) {
	d := NewLoopDetector(3, 2)
	d.AddCall("bash", mustInput(t, `{"command":"ls"}`))
	assertTrue(t, d.AddCall("bash", mustInput(t, `{"command":"ls"}`)))
}

func TestLoopNormalizationStripsStrings(t *testing.T) {
	d := NewLoopDetector(3, 2)
	d.AddCall("bash", mustInput(t, `{"command":"ls"}`))
	assertTrue(t, d.AddCall("bash", mustInput(t, `{"command":"  ls  "}`)))
}

func TestLoopIgnoredKeysDontAffect(t *testing.T) {
	d := NewLoopDetector(3, 2)
	d.AddCall("bash", mustInput(t, `{"command":"ls","timestamp":1.0}`))
	assertTrue(t, d.AddCall("bash", mustInput(t, `{"command":"ls","timestamp":2.0}`)))
}

func TestLoopABABAlternating(t *testing.T) {
	d := NewLoopDetector(4, 99) // threshold 故意拉高，让 ABAB 触发
	d.AddCall("bash", mustInput(t, `{"command":"ls"}`))
	d.AddCall("read_file", mustInput(t, `{"path":"a"}`))
	d.AddCall("bash", mustInput(t, `{"command":"pwd"}`))
	assertTrue(t, d.AddCall("read_file", mustInput(t, `{"path":"b"}`)))
}

func TestLoopDifferentToolsNotLoop(t *testing.T) {
	d := NewLoopDetector(3, 2)
	var last bool
	for _, tool := range []string{"bash", "read_file", "write_file", "bash"} {
		last = d.AddCall(tool, mustInput(t, `{"x":1}`))
	}
	// bash 出现两次但窗口内同指纹 ≤1，且 window=3 不触发 ABAB → 不判循环
	assertFalse(t, last)
}

// === ProgressTracker（对应 Python TestProgressTracker）===

func progressResult(content string) []map[string]interface{} {
	return []map[string]interface{}{{"content": content}}
}

func TestProgressNotEnoughHistory(t *testing.T) {
	p := NewProgressTracker(3, 0.9)
	assertFalse(t, p.AddResult(progressResult("first")))
	assertFalse(t, p.AddResult(progressResult("second")))
}

func TestProgressIdenticalTriggers(t *testing.T) {
	p := NewProgressTracker(3, 0.9)
	var res bool
	for i := 0; i < 3; i++ {
		res = p.AddResult(progressResult("same content always"))
	}
	assertTrue(t, res)
}

func TestProgressDiverseNoTrigger(t *testing.T) {
	p := NewProgressTracker(3, 0.9)
	p.AddResult(progressResult("apple banana cherry"))
	p.AddResult(progressResult("dog elephant frog"))
	assertFalse(t, p.AddResult(progressResult("xylophone yacht zebra")))
}

// === BudgetController（对应 Python TestBudgetController）===

func TestBudgetTimeoutNotEarly(t *testing.T) {
	b := NewBudgetController(60, 1000)
	tr, msg := b.CheckTimeout()
	assertFalse(t, tr)
	if msg != "" {
		t.Errorf("期望空 msg，得到 %q", msg)
	}
}

func TestBudgetTimeoutAfterThreshold(t *testing.T) {
	b := NewBudgetController(0, 1000)
	time.Sleep(50 * time.Millisecond)
	tr, msg := b.CheckTimeout()
	assertTrue(t, tr)
	if !strings.Contains(strings.ToLower(msg), "timeout") {
		t.Errorf("期望含 timeout，得到 %q", msg)
	}
}

func TestBudgetTokenUnder(t *testing.T) {
	b := NewBudgetController(60, 1000)
	over, _ := b.CheckTokenBudget(500)
	assertFalse(t, over)
}

func TestBudgetTokenOver(t *testing.T) {
	b := NewBudgetController(60, 1000)
	over, msg := b.CheckTokenBudget(2000)
	assertTrue(t, over)
	if !strings.Contains(strings.ToLower(msg), "budget") {
		t.Errorf("期望含 budget，得到 %q", msg)
	}
}
