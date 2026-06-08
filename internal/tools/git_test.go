package tools

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// initGitRepo 在 dir 初始化一个可提交的 git 仓库（配 user）；git 不可用则 skip。
func initGitRepo(t *testing.T, dir string) {
	t.Helper()
	run := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Skipf("git 不可用或初始化失败(%v): %s", err, out)
		}
	}
	run("init")
	run("config", "user.email", "test@example.com")
	run("config", "user.name", "Test")
	run("config", "commit.gpgsign", "false")
}

func TestValidateBranchName(t *testing.T) {
	for _, b := range []string{"", "/foo", "foo/", "a..b", "foo bar", "foo:bar"} {
		if validateBranchName(b) == "" {
			t.Errorf("应判非法: %q", b)
		}
	}
	for _, g := range []string{"main", "feature/x", "release-1.2.3", "a_b.c"} {
		if validateBranchName(g) != "" {
			t.Errorf("应判合法: %q", g)
		}
	}
}

func TestGitNotARepo(t *testing.T) {
	g := &gitContext{workDir: t.TempDir()}
	if r := g.gitStatus(nil); !r.Error {
		t.Error("非 git 仓库 git_status 应返回 error")
	}
}

func TestSafePathspecRejectsMagicAndEscape(t *testing.T) {
	g := &gitContext{workDir: t.TempDir()}
	if _, err := g.safePathspec([]string{":(top)"}); err == nil {
		t.Error("应拒绝 pathspec magic（: 前缀）")
	}
	if _, err := g.safePathspec([]string{"../escape"}); err == nil {
		t.Error("应拒绝逃逸路径")
	}
}

func TestGitAddCommitRoundtrip(t *testing.T) {
	wd := t.TempDir()
	initGitRepo(t, wd)
	g := &gitContext{workDir: wd}

	if err := os.WriteFile(filepath.Join(wd, "hello.txt"), []byte("hi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// git_add
	if r := g.gitAdd(map[string]interface{}{"paths": []interface{}{"hello.txt"}}); r.Error || !r.Changed {
		t.Fatalf("git_add 应成功: %+v", r)
	}
	// git_commit
	if r := g.gitCommit(map[string]interface{}{"message": "add hello"}); r.Error || !r.Changed || !r.Done {
		t.Fatalf("git_commit 应成功: %+v", r)
	}
	// git_log 应含 commit message
	if r := g.gitLog(map[string]interface{}{}); !strings.Contains(asStr(r.Content), "add hello") {
		t.Errorf("git_log 应含 commit message: %q", asStr(r.Content))
	}
	// git_current_branch 应返回分支名
	if r := g.gitCurrentBranch(nil); r.Error || asStr(r.Content) == "" {
		t.Errorf("git_current_branch 应返回分支名: %+v", r)
	}
	// 无新 staged → git_commit 应报错
	if r := g.gitCommit(map[string]interface{}{"message": "empty commit"}); !r.Error {
		t.Error("无 staged 改动时 git_commit 应报错")
	}
}

func TestGitCommitMessageTooShort(t *testing.T) {
	wd := t.TempDir()
	initGitRepo(t, wd)
	g := &gitContext{workDir: wd}
	if r := g.gitCommit(map[string]interface{}{"message": "ab"}); !r.Error {
		t.Error("message < 3 字符应报错")
	}
}

func TestGitBranchCreate(t *testing.T) {
	wd := t.TempDir()
	initGitRepo(t, wd)
	g := &gitContext{workDir: wd}
	// 先建一个 commit，让 HEAD 有依附
	_ = os.WriteFile(filepath.Join(wd, "a.txt"), []byte("x"), 0o644)
	g.gitAdd(map[string]interface{}{"paths": []interface{}{"a.txt"}})
	g.gitCommit(map[string]interface{}{"message": "init commit"})

	if r := g.gitBranchCreate(map[string]interface{}{"name": "feature/test"}); r.Error || !r.Changed {
		t.Fatalf("git_branch_create 应成功: %+v", r)
	}
	if r := g.gitBranchCreate(map[string]interface{}{"name": "bad..name"}); !r.Error {
		t.Error("非法分支名应报错")
	}
}

func asStr(v interface{}) string {
	s, _ := v.(string)
	return s
}
