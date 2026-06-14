// Package role 是角色子系统（对标 Python core/role_registry.py）：
// 加载 roles/<name>/role.yml 构造 Profile，产出 tools.RoleProfile 注入 Dispatcher。
//
// 运行时优先读磁盘 WORKDIR/roles/（开发模式，改 role.yml 即时生效）；单 exe 无磁盘 roles/
// 时由调用方（cmd/atlas-repl）回退到编译期 //go:embed 的 RolesFS，经 LoadRegistryFS 加载——
// 对齐 Python role_registry.py 的 WORKDIR→_MEIPASS 回退（方案 §4.9，零 cgo 消除 _MEIPASS）。
package role

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"atlas/internal/tools"
)

// Profile 是单个角色的完整定义（对标 Python RoleProfile）。
type Profile struct {
	Name                 string
	DisplayName          string
	Description          string
	Version              string
	SystemPromptTemplate string

	CoreTools       []string
	RolePack        []string
	EnableSubagent  bool
	EnableTeammates bool
	EnableGit       bool
	EnableSSH       bool

	SkillsDir string
	Workspace string
	LLM       map[string]interface{}
	Config    map[string]interface{}
}

// roleYAML 是 role.yml 的反序列化结构（指针 bool 区分「未设置」与「显式 false」）。
type roleYAML struct {
	Name                 string `yaml:"name"`
	DisplayName          string `yaml:"display_name"`
	Description          string `yaml:"description"`
	Version              string `yaml:"version"`
	SystemPromptTemplate string `yaml:"system_prompt_template"`
	Tools                struct {
		Core            []string `yaml:"core"`
		RolePack        []string `yaml:"role_pack"`
		EnableSubagent  *bool    `yaml:"enable_subagent"`
		EnableTeammates *bool    `yaml:"enable_teammates"`
		EnableGit       *bool    `yaml:"enable_git"`
		EnableSSH       *bool    `yaml:"enable_ssh"`
	} `yaml:"tools"`
	SkillsDir string                 `yaml:"skills_dir"`
	Workspace string                 `yaml:"workspace"`
	LLM       map[string]interface{} `yaml:"llm"`
	Config    map[string]interface{} `yaml:"config"`
}

// Registry 持有已加载的角色（对标 Python RoleRegistry）。
type Registry struct {
	profiles map[string]*Profile
}

// LoadRegistry 扫描磁盘 rolesDir 下每个子目录的 role.yml（开发模式）。目录不存在时返回
// 空 Registry（允许在非 atlas 仓库 / 测试环境运行，对齐 Python 静默跳过）。底层经
// os.DirFS 复用 loadRegistryFS，与 embed 回退路径共用同一套加载逻辑。
func LoadRegistry(rolesDir string) (*Registry, error) {
	return loadRegistryFS(os.DirFS(rolesDir))
}

// LoadRegistryFS 从任意 fs.FS（典型为 embed.FS 经 fs.Sub 取的 roles 子树）加载角色，供单
// exe 无磁盘 roles/ 时回退（对标 Python _resource_root()/roles 的 _MEIPASS 分支）。
func LoadRegistryFS(fsys fs.FS) (*Registry, error) {
	return loadRegistryFS(fsys)
}

// loadRegistryFS 是磁盘与 embed 两条路径共享的加载核心：遍历 fsys 根下子目录，读各自的
// role.yml → parseRole → 查重。fs.ReadDir 已按文件名排序（与 os.ReadDir / Python
// sorted(iterdir()) 一致），保证加载顺序稳定。
func loadRegistryFS(fsys fs.FS) (*Registry, error) {
	reg := &Registry{profiles: map[string]*Profile{}}
	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return reg, nil // 目录不存在静默跳过
		}
		return nil, err
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		ymlPath := path.Join(e.Name(), "role.yml")
		data, err := fs.ReadFile(fsys, ymlPath)
		if err != nil {
			continue // 无 role.yml 跳过
		}
		p, err := parseRole(data)
		if err != nil {
			return nil, fmt.Errorf("加载 %s 失败: %w", ymlPath, err)
		}
		if _, dup := reg.profiles[p.Name]; dup {
			return nil, fmt.Errorf("重复角色名 %q", p.Name)
		}
		reg.profiles[p.Name] = p
	}
	return reg, nil
}

func parseRole(data []byte) (*Profile, error) {
	var ry roleYAML
	if err := yaml.Unmarshal(data, &ry); err != nil {
		return nil, err
	}
	if ry.Name == "" {
		return nil, fmt.Errorf("'name' 必填")
	}
	if ry.DisplayName == "" {
		return nil, fmt.Errorf("'display_name' 必填")
	}
	boolOr := func(p *bool, def bool) bool {
		if p == nil {
			return def
		}
		return *p
	}
	return &Profile{
		Name:                 ry.Name,
		DisplayName:          ry.DisplayName,
		Description:          ry.Description,
		Version:              orDefault(ry.Version, "0.1.0"),
		SystemPromptTemplate: ry.SystemPromptTemplate,
		CoreTools:            ry.Tools.Core,
		RolePack:             ry.Tools.RolePack,
		EnableSubagent:       boolOr(ry.Tools.EnableSubagent, true), // 默认 true（对齐 Python）
		EnableTeammates:      boolOr(ry.Tools.EnableTeammates, false),
		EnableGit:            boolOr(ry.Tools.EnableGit, false),
		EnableSSH:            boolOr(ry.Tools.EnableSSH, false),
		SkillsDir:            orDefault(ry.SkillsDir, "skills"),
		Workspace:            orDefault(ry.Workspace, "."),
		LLM:                  ry.LLM,
		Config:               ry.Config,
	}, nil
}

func orDefault(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

// Get 按名取角色；不存在返回 error（列出可用角色）。
func (r *Registry) Get(name string) (*Profile, error) {
	p, ok := r.profiles[name]
	if !ok {
		return nil, fmt.Errorf("角色 %q 未找到；可用: %v", name, r.List())
	}
	return p, nil
}

// List 返回所有角色名（排序）。
func (r *Registry) List() []string {
	names := make([]string, 0, len(r.profiles))
	for n := range r.profiles {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// ToolsProfile 把角色的工具白名单转成 tools.RoleProfile（注入 Dispatcher）。
func (p *Profile) ToolsProfile() *tools.RoleProfile {
	return &tools.RoleProfile{
		CoreTools:       p.CoreTools,
		RolePack:        p.RolePack,
		EnableGit:       p.EnableGit,
		EnableSSH:       p.EnableSSH,
		EnableSubagent:  p.EnableSubagent,
		EnableTeammates: p.EnableTeammates,
	}
}

// RenderSystemPrompt 渲染 system prompt：替换模板里的 {workdir}/{skills} 占位，末尾拼接
// 循环防护提示尾巴 guardTail（对标 Python _render_system_prompt）。用 ReplaceAll 而非
// str.format 语义，避免模板里裸 {} 被误当占位。
func (p *Profile) RenderSystemPrompt(workdir, skills, guardTail string) string {
	out := p.SystemPromptTemplate
	out = strings.ReplaceAll(out, "{workdir}", workdir)
	out = strings.ReplaceAll(out, "{skills}", skills)
	return out + guardTail
}
