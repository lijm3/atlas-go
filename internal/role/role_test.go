package role

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
)

func writeRole(t *testing.T, rolesDir, name, yml string) {
	t.Helper()
	dir := filepath.Join(rolesDir, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "role.yml"), []byte(yml), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestLoadCodingRole(t *testing.T) {
	rolesDir := t.TempDir()
	writeRole(t, rolesDir, "coding", `name: coding
display_name: "编程助手"
system_prompt_template: |
  你在 {workdir} 工作。技能：{skills}
tools:
  core: []
  role_pack: []
  enable_subagent: true
  enable_teammates: true
  enable_git: true
  enable_ssh: true
`)
	reg, err := LoadRegistry(rolesDir)
	if err != nil {
		t.Fatal(err)
	}
	p, err := reg.Get("coding")
	if err != nil {
		t.Fatal(err)
	}
	if !p.EnableGit || !p.EnableSSH || !p.EnableSubagent || !p.EnableTeammates {
		t.Error("coding 应全开 git/ssh/subagent/teammates")
	}
	if len(p.CoreTools) != 0 {
		t.Errorf("core 应为空，得到 %v", p.CoreTools)
	}
	// ToolsProfile 转换正确
	tp := p.ToolsProfile()
	if !tp.EnableGit || !tp.EnableTeammates {
		t.Error("ToolsProfile 白名单转换错误")
	}
	// system prompt 渲染：替换 {workdir}/{skills} + 拼 guardTail
	sp := p.RenderSystemPrompt("E:/work", "(no skills)", "\n<GUARD>")
	if !strings.Contains(sp, "你在 E:/work 工作") || !strings.Contains(sp, "技能：(no skills)") {
		t.Errorf("占位替换失败: %q", sp)
	}
	if !strings.HasSuffix(sp, "<GUARD>") {
		t.Error("应拼接 guardTail 尾巴")
	}
}

func TestLoadRegistryMissing(t *testing.T) {
	reg, err := LoadRegistry(filepath.Join(t.TempDir(), "nonexist"))
	if err != nil {
		t.Fatalf("不存在的 roles 目录应静默跳过，得到 err: %v", err)
	}
	if len(reg.List()) != 0 {
		t.Error("不存在目录应得到空 registry")
	}
}

func TestRoleMissingRequiredField(t *testing.T) {
	rolesDir := t.TempDir()
	writeRole(t, rolesDir, "bad", "description: 缺 name 和 display_name\n")
	if _, err := LoadRegistry(rolesDir); err == nil {
		t.Error("缺 name/display_name 应报错")
	}
}

func TestRealCodingRoleYAML(t *testing.T) {
	// 加载仓库根的真实 roles/coding/role.yml（测试 cwd=internal/role，回溯两级）
	reg, err := LoadRegistry(filepath.Join("..", "..", "roles"))
	if err != nil {
		t.Fatalf("加载真实 roles 失败: %v", err)
	}
	p, err := reg.Get("coding")
	if err != nil {
		t.Fatalf("真实 coding 角色加载失败: %v", err)
	}
	if !strings.Contains(p.SystemPromptTemplate, "{workdir}") {
		t.Error("真实 coding 模板应含 {workdir} 占位")
	}
	if !p.EnableGit || !p.EnableSSH {
		t.Error("真实 coding 应开 git/ssh")
	}
}

// TestLoadRegistryFS 验证从内存 fs.FS（与 embed 回退共用同一入口）加载角色：多角色、
// 子目录遍历、bool 解析均与磁盘路径一致。
func TestLoadRegistryFS(t *testing.T) {
	fsys := fstest.MapFS{
		"coding/role.yml": &fstest.MapFile{Data: []byte("name: coding\n" +
			"display_name: \"编程助手\"\n" +
			"tools:\n  enable_git: true\n  enable_ssh: true\n")},
		"other/role.yml": &fstest.MapFile{Data: []byte("name: other\ndisplay_name: \"其他\"\n")},
	}
	reg, err := LoadRegistryFS(fsys)
	if err != nil {
		t.Fatal(err)
	}
	if got := reg.List(); len(got) != 2 {
		t.Fatalf("应加载 2 个角色，得到 %v", got)
	}
	p, err := reg.Get("coding")
	if err != nil {
		t.Fatal(err)
	}
	if !p.EnableGit || !p.EnableSSH {
		t.Error("coding 应开 git/ssh")
	}
}
