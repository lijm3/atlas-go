package tools

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTodoManager(t *testing.T) {
	tm := NewTodoManager()
	out, err := tm.Update([]map[string]interface{}{
		{"content": "task1", "status": "in_progress", "activeForm": "doing task1"},
		{"content": "task2", "status": "pending", "activeForm": "later"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "[>] task1 <- doing task1") {
		t.Errorf("in_progress 渲染异常: %s", out)
	}
	if !strings.Contains(out, "[ ] task2") || !strings.Contains(out, "(0/2 已完成)") {
		t.Errorf("渲染异常: %s", out)
	}
	if !tm.HasOpenItems() {
		t.Error("应有未完成项")
	}
	// 两个 in_progress → error
	if _, err := tm.Update([]map[string]interface{}{
		{"content": "a", "status": "in_progress", "activeForm": "x"},
		{"content": "b", "status": "in_progress", "activeForm": "y"},
	}); err == nil {
		t.Error("两个 in_progress 应报错")
	}
	// 缺 content → error
	if _, err := tm.Update([]map[string]interface{}{{"status": "pending", "activeForm": "x"}}); err == nil {
		t.Error("缺 content 应报错")
	}
}

func TestTodoTool(t *testing.T) {
	d := NewDispatcher(nil)
	RegisterTodoTool(d, NewTodoManager())
	out, _ := d.Handler("TodoWrite").Run(map[string]interface{}{
		"items": []interface{}{
			map[string]interface{}{"content": "c", "status": "pending", "activeForm": "a"},
		},
	}).ToLLMFormat().(string)
	if !strings.Contains(out, "[ ] c") {
		t.Errorf("TodoWrite 输出异常: %s", out)
	}
}

func TestSkillLoader(t *testing.T) {
	dir := t.TempDir()
	sk := filepath.Join(dir, "demo")
	os.MkdirAll(sk, 0o755)
	os.WriteFile(filepath.Join(sk, "SKILL.md"),
		[]byte("---\nname: demo\ndescription: 演示技能\n---\n技能正文内容"), 0o644)

	sl := NewSkillLoader(dir)
	if !strings.Contains(sl.Descriptions(), "demo: 演示技能") {
		t.Errorf("descriptions 异常: %s", sl.Descriptions())
	}
	body := sl.Load("demo")
	if !strings.Contains(body, `<skill name="demo">`) || !strings.Contains(body, "技能正文内容") {
		t.Errorf("load 异常: %s", body)
	}
	if !strings.Contains(sl.Load("nope"), "Error: Unknown skill") {
		t.Error("未知技能应报错")
	}
}

func TestSkillLoaderEmpty(t *testing.T) {
	sl := NewSkillLoader(filepath.Join(t.TempDir(), "nonexist"))
	if sl.Descriptions() != "(no skills)" {
		t.Errorf("空技能目录应返回 (no skills)，得到 %q", sl.Descriptions())
	}
}

func TestCompressTool(t *testing.T) {
	d := NewDispatcher(nil)
	RegisterCompressTool(d)
	out, _ := d.Handler("compress").Run(map[string]interface{}{}).ToLLMFormat().(string)
	if !strings.Contains(out, "Compressing...") {
		t.Errorf("compress 工具输出异常: %s", out)
	}
}
