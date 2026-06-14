package atlas

import (
	"io/fs"
	"testing"

	"atlas/internal/role"
)

// TestEmbeddedRolesLoad 验证 //go:embed all:roles 确实把 roles/coding/role.yml 打进了
// 二进制，且经 fs.Sub + role.LoadRegistryFS 能加载出 coding——这是单 exe 无磁盘 roles/
// 时角色回退链路的端到端保证（P6 打包前置）。
func TestEmbeddedRolesLoad(t *testing.T) {
	sub, err := fs.Sub(RolesFS, "roles")
	if err != nil {
		t.Fatal(err)
	}
	reg, err := role.LoadRegistryFS(sub)
	if err != nil {
		t.Fatalf("从内嵌 RolesFS 加载失败: %v", err)
	}
	p, err := reg.Get("coding")
	if err != nil {
		t.Fatalf("内嵌资源应含 coding 角色: %v", err)
	}
	if !p.EnableGit || !p.EnableSSH {
		t.Error("内嵌 coding 角色应开 git/ssh")
	}
	if p.SystemPromptTemplate == "" {
		t.Error("内嵌 coding 角色应有 system_prompt_template")
	}
}
