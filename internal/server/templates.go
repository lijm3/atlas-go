package server

import (
	"io/fs"
	"net/http"
	"os"
	"path/filepath"

	rootassets "atlas"

	"gopkg.in/yaml.v3"
)

// handleRoleTemplates（GET /roles/{name}/templates）：加载 roles/<name>/templates.yml，
// 规范化为前端只取的 4 字段；无配置 / 解析失败返回空列表（前端有兜底卡）。
func (s *Server) handleRoleTemplates(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	items := s.readTemplatesYAML(name)
	out := make([]map[string]string, 0, len(items))
	for _, t := range items {
		out = append(out, map[string]string{
			"title":       t["title"],
			"icon":        orDefaultStr(t["icon"], "✨"),
			"description": t["description"],
			"prompt":      t["prompt"],
		})
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"role": name, "templates": out})
}

// readTemplatesYAML 读 roles/<name>/templates.yml：磁盘 WORKDIR/roles 优先，否则内嵌
// RolesFS（与角色加载同一回退）；不存在 / 解析失败返回 nil。
func (s *Server) readTemplatesYAML(name string) []map[string]string {
	var raw []byte
	diskPath := filepath.Join(s.rt.Cfg.WorkDir, "roles", name, "templates.yml")
	if b, err := os.ReadFile(diskPath); err == nil {
		raw = b
	} else if sub, serr := fs.Sub(rootassets.RolesFS, "roles"); serr == nil {
		if b, rerr := fs.ReadFile(sub, name+"/templates.yml"); rerr == nil {
			raw = b
		}
	}
	if raw == nil {
		return nil
	}
	var doc struct {
		Templates []map[string]string `yaml:"templates"`
	}
	if yaml.Unmarshal(raw, &doc) != nil {
		return nil
	}
	return doc.Templates
}

func orDefaultStr(s, def string) string {
	if s == "" {
		return def
	}
	return s
}
