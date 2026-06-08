package config

import (
	"path/filepath"
	"testing"
)

// TestGetEnvBool 复刻 Python `os.environ.get(...).lower() in ("1","true","yes")`：
// 仅 1/true/yes（忽略大小写与首尾空白）为真，其余为假。
func TestGetEnvBool(t *testing.T) {
	cases := []struct {
		val  string
		want bool
	}{
		{"1", true}, {"true", true}, {"TRUE", true}, {"yes", true}, {"YES", true},
		{" Yes ", true}, {"0", false}, {"false", false}, {"no", false},
		{"", false}, {"2", false}, {"on", false},
	}
	for _, c := range cases {
		t.Setenv("X_BOOL", c.val)
		if got := getEnvBool("X_BOOL", false); got != c.want {
			t.Errorf("getEnvBool(%q) = %v, 期望 %v", c.val, got, c.want)
		}
	}
}

// TestGetEnvBoolDefault 未设置时返回默认值。
func TestGetEnvBoolDefault(t *testing.T) {
	if !getEnvBool("X_UNSET_BOOL_KEY", true) {
		t.Error("未设置的 key 应返回默认值 true")
	}
}

// TestGetEnvIntFallback 解析失败或不存在时回退默认值。
func TestGetEnvIntFallback(t *testing.T) {
	if got := getEnvInt("X_UNSET_INT_KEY", 42); got != 42 {
		t.Errorf("未设置应回退 42，得到 %d", got)
	}
	t.Setenv("X_INT", "notnumber")
	if got := getEnvInt("X_INT", 7); got != 7 {
		t.Errorf("非法值应回退 7，得到 %d", got)
	}
	t.Setenv("X_INT", "123")
	if got := getEnvInt("X_INT", 7); got != 123 {
		t.Errorf("合法值应为 123，得到 %d", got)
	}
}

// TestLoadPaths 校验派生路径基于 WorkDir 正确拼接（对标 Python settings 的目录常量）。
func TestLoadPaths(t *testing.T) {
	cfg := Load()
	if cfg.WorkDir == "" {
		t.Fatal("WorkDir 不应为空")
	}
	checks := map[string]struct{ got, want string }{
		"DBPath":        {cfg.DBPath, filepath.Join(cfg.WorkDir, ".gena.db")},
		"TeamDir":       {cfg.TeamDir, filepath.Join(cfg.WorkDir, ".team")},
		"SkillsDir":     {cfg.SkillsDir, filepath.Join(cfg.WorkDir, "skills")},
		"TranscriptDir": {cfg.TranscriptDir, filepath.Join(cfg.WorkDir, ".transcripts")},
	}
	for name, c := range checks {
		if c.got != c.want {
			t.Errorf("%s = %q, 期望 %q", name, c.got, c.want)
		}
	}
}

// TestLoadDefaults 校验关键缺省值与 Python 版一致（仅查不易被环境覆盖的循环控制项）。
func TestLoadDefaults(t *testing.T) {
	cfg := Load()
	// 这些循环控制项极少在测试环境被显式设置，可安全断言默认值。
	if cfg.ProgressSimilarityThreshold != 0.9 {
		t.Errorf("ProgressSimilarityThreshold 默认应为 0.9，得到 %v", cfg.ProgressSimilarityThreshold)
	}
}

// TestLoadEnvFilesNoPanic 确认两段式 .env 加载在缺文件时不报错（文件不存在被忽略）。
func TestLoadEnvFilesNoPanic(t *testing.T) {
	loadEnvFiles() // 不应 panic；缺 .env 时静默跳过
}
