// Package pathutil 提供路径安全工具（对标 Python utils/path_utils.py）。
package pathutil

import (
	"fmt"
	"path/filepath"
	"strings"
)

// SafePath 把 p 解析到 workDir 内的绝对路径，防止 ../ 或绝对路径逃逸工作目录
// （对标 Python safe_path：(WORKDIR/p).resolve() + is_relative_to(WORKDIR)）。
//
// 与 Python 的差异：暂用 Clean + 前缀校验，不解析符号链接（Python resolve() 会
// 解析 symlink）。这足以防 ../ 与绝对越界；symlink 逃逸防护标 TODO（后续用
// filepath.EvalSymlinks 对已存在路径加固）。
func SafePath(workDir, p string) (string, error) {
	wd, err := filepath.Abs(workDir)
	if err != nil {
		return "", err
	}
	var joined string
	if filepath.IsAbs(p) {
		joined = p // 对应 pathlib：WORKDIR / 绝对路径 = 绝对路径
	} else {
		joined = filepath.Join(wd, p)
	}
	abs, err := filepath.Abs(joined)
	if err != nil {
		return "", err
	}
	clean := filepath.Clean(abs)
	if !within(clean, wd) {
		return "", fmt.Errorf("路径逃逸工作空间: %s", p)
	}
	return clean, nil
}

// within 判断 path 是否在 base 内（base 本身或其子路径）。
func within(path, base string) bool {
	if path == base {
		return true
	}
	rel, err := filepath.Rel(base, path)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
