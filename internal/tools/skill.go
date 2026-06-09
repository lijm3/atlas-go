package tools

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"atlas/internal/loopctl"
)

// SkillLoader 按需加载技能文档（对标 Python managers/skill_loader.py）：
// 扫描 skillsDir 下所有 SKILL.md，解析 YAML 前置元数据（name/description）。
type SkillLoader struct {
	skills map[string]skillDoc
	order  []string
}

type skillDoc struct {
	description string
	body        string
}

// 前置元数据正则：(?s) 让 . 匹配换行（对齐 Python re.DOTALL）。
var skillFrontMatterRe = regexp.MustCompile(`(?s)^---\n(.*?)\n---\n(.*)`)

// NewSkillLoader 扫描 skillsDir 下的 SKILL.md（目录不存在时返回空 loader，对齐 Python）。
func NewSkillLoader(skillsDir string) *SkillLoader {
	sl := &SkillLoader{skills: map[string]skillDoc{}}
	_ = filepath.WalkDir(skillsDir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || d.Name() != "SKILL.md" {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		text := string(data)
		name := filepath.Base(filepath.Dir(path))
		meta := map[string]string{}
		body := text
		if m := skillFrontMatterRe.FindStringSubmatch(text); m != nil {
			for _, line := range strings.Split(strings.TrimSpace(m[1]), "\n") {
				if i := strings.Index(line, ":"); i >= 0 {
					meta[strings.TrimSpace(line[:i])] = strings.TrimSpace(line[i+1:])
				}
			}
			body = strings.TrimSpace(m[2])
		}
		if n, ok := meta["name"]; ok && n != "" {
			name = n
		}
		if _, dup := sl.skills[name]; !dup {
			sl.order = append(sl.order, name)
		}
		sl.skills[name] = skillDoc{description: meta["description"], body: body}
		return nil
	})
	sort.Strings(sl.order)
	return sl
}

// Descriptions 返回所有技能的简短描述（对标 Python descriptions）。
func (sl *SkillLoader) Descriptions() string {
	if len(sl.skills) == 0 {
		return "(no skills)"
	}
	lines := make([]string, 0, len(sl.order))
	for _, n := range sl.order {
		desc := sl.skills[n].description
		if desc == "" {
			desc = "-"
		}
		lines = append(lines, "  - "+n+": "+desc)
	}
	return strings.Join(lines, "\n")
}

// Load 加载指定技能完整内容，包在 <skill> 标签里（对标 Python load）。
func (sl *SkillLoader) Load(name string) string {
	s, ok := sl.skills[name]
	if !ok {
		avail := make([]string, 0, len(sl.skills))
		for n := range sl.skills {
			avail = append(avail, n)
		}
		sort.Strings(avail)
		return "Error: Unknown skill '" + name + "'. Available: " + strings.Join(avail, ", ")
	}
	return "<skill name=\"" + name + "\">\n" + s.body + "\n</skill>"
}

// RegisterSkillTool 注册 load_skill 工具。
func RegisterSkillTool(d *Dispatcher, sl *SkillLoader) {
	d.Register(&funcTool{
		name:   "load_skill",
		schema: schema("load_skill", "Load specialized knowledge by name.", map[string]interface{}{"name": strProp()}, "name"),
		run: func(in map[string]interface{}) *loopctl.ToolResult {
			name, _ := in["name"].(string)
			out := sl.Load(name)
			ok := !strings.HasPrefix(out, "Error:")
			return &loopctl.ToolResult{Content: out, Changed: false, Done: true, Error: !ok}
		},
	})
}
