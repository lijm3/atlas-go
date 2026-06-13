package tools

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"

	"atlas/internal/loopctl"
	"atlas/internal/pathutil"
)

const (
	sshConnectTimeout = 10 * time.Second
	sshExecTimeout    = 120
	sshMaxOutputBytes = 50000
)

// 远程命令黑名单（与本地 run_bash 同步，且额外禁 sudo）。
var remoteDangerous = []string{"rm -rf /", "sudo", "shutdown", "reboot", "> /dev/"}

// hostConfig 单台主机连接配置（对标 Python HostConfig）。凭据三选一。
type hostConfig struct {
	Name          string
	Hostname      string
	Port          int
	Username      string
	KeyPath       string // ① 私钥路径
	PassphraseEnv string // ① passphrase 环境变量名
	PasswordEnv   string // ② 密码环境变量名（预登记）
	PasswordPlain string // ③ 运行时明文（仅内存）
	AllowedPrefix string // 远端路径白名单根（以 / 结尾）
	Description   string
	IsRuntime     bool
}

type sshConn struct {
	client *ssh.Client
	sftp   *sftp.Client
}

// sshPool 进程级 SSH 连接池（对标 Python SSHPool）。线程安全。
type sshPool struct {
	workDir        string
	teamDir        string
	knownHostsPath string
	mu             sync.Mutex
	hosts          map[string]*hostConfig // 预登记（ssh_hosts.json）
	runtimeHosts   map[string]*hostConfig // 运行时（内存）
	conns          map[string]*sshConn
}

func newSSHPool(workDir string) *sshPool {
	teamDir := filepath.Join(workDir, ".team")
	p := &sshPool{
		workDir:        workDir,
		teamDir:        teamDir,
		knownHostsPath: filepath.Join(teamDir, "known_hosts"),
		hosts:          map[string]*hostConfig{},
		runtimeHosts:   map[string]*hostConfig{},
		conns:          map[string]*sshConn{},
	}
	p.hosts = p.loadHostConfigs() // 加载失败返回空（不阻断）
	return p
}

// loadHostConfigs 读 .team/ssh_hosts.json（对标 Python _load_host_configs 的凭据校验）。
func (p *sshPool) loadHostConfigs() map[string]*hostConfig {
	out := map[string]*hostConfig{}
	data, err := os.ReadFile(filepath.Join(p.teamDir, "ssh_hosts.json"))
	if err != nil {
		return out // 文件不存在视为空配置
	}
	var doc struct {
		Hosts []map[string]interface{} `json:"hosts"`
	}
	if json.Unmarshal(data, &doc) != nil {
		return out
	}
	for _, h := range doc.Hosts {
		name, _ := h["name"].(string)
		if _, dup := h["password_plain"]; dup {
			// 明文密码禁止落盘；跳过该 host（Python 直接抛错，这里防御性跳过并继续）
			continue
		}
		keyPath, _ := h["key_path"].(string)
		passwordEnv, _ := h["password_env"].(string)
		// 严格互斥：key_path 与 password_env 必须且仅能配一项
		if (keyPath != "") == (passwordEnv != "") {
			continue
		}
		username, _ := h["username"].(string)
		hostname, _ := h["hostname"].(string)
		port := 22
		if v, ok := toInt(h["port"]); ok {
			port = v
		}
		prefix, _ := h["allowed_prefix"].(string)
		desc, _ := h["description"].(string)
		passphraseEnv, _ := h["passphrase_env"].(string)
		if keyPath != "" {
			keyPath = expandUser(keyPath)
		}
		out[name] = &hostConfig{
			Name: name, Hostname: hostname, Port: port, Username: username,
			KeyPath: keyPath, PassphraseEnv: passphraseEnv, PasswordEnv: passwordEnv,
			AllowedPrefix: strings.TrimRight(prefix, "/") + "/",
			Description:   desc, IsRuntime: false,
		}
	}
	return out
}

func expandUser(p string) string {
	if strings.HasPrefix(p, "~") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, p[1:])
		}
	}
	return p
}

// listHosts 复刻 Python list_hosts 的表格输出。
func (p *sshPool) listHosts() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	all := map[string]*hostConfig{}
	for k, v := range p.hosts {
		all[k] = v
	}
	for k, v := range p.runtimeHosts {
		all[k] = v
	}
	if len(all) == 0 {
		return "(no hosts; use ssh_add_host(...) or fill .team/ssh_hosts.json)"
	}
	rows := []string{"name | user@host:port | mode | allowed_prefix | desc"}
	for _, h := range all {
		mode := "pwd-runtime"
		if h.KeyPath != "" {
			mode = "key"
		} else if h.PasswordEnv != "" {
			mode = "pwd-env"
		}
		scope := ""
		if h.IsRuntime {
			scope = " [runtime]"
		}
		rows = append(rows, fmt.Sprintf("%s%s | %s@%s:%d | %s | %s | %s",
			h.Name, scope, h.Username, h.Hostname, h.Port, mode, h.AllowedPrefix, h.Description))
	}
	return strings.Join(rows, "\n")
}

func (p *sshPool) getHost(name string) (*hostConfig, error) {
	if h := p.runtimeHosts[name]; h != nil {
		return h, nil
	}
	if h := p.hosts[name]; h != nil {
		return h, nil
	}
	return nil, fmt.Errorf("主机 '%s' 未注册", name)
}

func (p *sshPool) registerRuntimeHost(name, hostname, username, password, allowedPrefix string, port int, description string) (string, error) {
	if name == "" || hostname == "" || username == "" || password == "" || allowedPrefix == "" {
		return "", fmt.Errorf("name / hostname / username / password / allowed_prefix 都必须非空")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if description == "" {
		description = "(runtime)"
	}
	p.runtimeHosts[name] = &hostConfig{
		Name: name, Hostname: hostname, Port: port, Username: username,
		PasswordPlain: password, AllowedPrefix: strings.TrimRight(allowedPrefix, "/") + "/",
		Description: description, IsRuntime: true,
	}
	if old := p.conns[name]; old != nil {
		closeConn(old)
		delete(p.conns, name)
	}
	return fmt.Sprintf("已注册运行时主机 '%s' (%s@%s:%d) [memory-only]", name, username, hostname, port), nil
}

func (p *sshPool) unregisterRuntimeHost(name string) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if _, ok := p.runtimeHosts[name]; !ok {
		return fmt.Sprintf("主机 '%s' 不存在或不是运行时主机", name)
	}
	delete(p.runtimeHosts, name)
	if old := p.conns[name]; old != nil {
		closeConn(old)
		delete(p.conns, name)
	}
	return fmt.Sprintf("已删除运行时主机 '%s'", name)
}

// remoteSafePath 远端路径白名单约束（对标 Python _remote_safe_path，纯 POSIX）。
func remoteSafePath(host *hostConfig, p string) (string, error) {
	if !strings.HasPrefix(p, "/") {
		p = host.AllowedPrefix + p
	}
	var parts []string
	for _, seg := range strings.Split(p, "/") {
		switch seg {
		case "", ".":
			continue
		case "..":
			if len(parts) > 0 {
				parts = parts[:len(parts)-1]
			}
		default:
			parts = append(parts, seg)
		}
	}
	normalized := "/" + strings.Join(parts, "/")
	if !strings.HasPrefix(normalized+"/", host.AllowedPrefix) {
		return "", fmt.Errorf("远端路径 %s 越出主机 '%s' 的白名单 %s", normalized, host.Name, host.AllowedPrefix)
	}
	return normalized, nil
}

func checkRemoteCommand(command string) string {
	for _, kw := range remoteDangerous {
		if strings.Contains(command, kw) {
			return fmt.Sprintf("远程命令被阻止(命中黑名单: %q)", kw)
		}
	}
	return ""
}

// connect 建立 SSH + SFTP（对标 Python _connect：accept-new known_hosts + 凭据三档）。
func (p *sshPool) connect(host *hostConfig) (*sshConn, error) {
	hkCallback, err := p.acceptNewHostKey()
	if err != nil {
		return nil, err
	}
	var auth ssh.AuthMethod
	switch {
	case host.KeyPath != "":
		var passphrase string
		if host.PassphraseEnv != "" {
			passphrase = os.Getenv(host.PassphraseEnv)
		}
		signer, err := loadPrivateKey(host.KeyPath, passphrase)
		if err != nil {
			return nil, err
		}
		auth = ssh.PublicKeys(signer)
	case host.PasswordEnv != "":
		pwd := os.Getenv(host.PasswordEnv)
		if pwd == "" {
			return nil, fmt.Errorf("主机 '%s' 配了 password_env=%s，但该环境变量为空", host.Name, host.PasswordEnv)
		}
		auth = ssh.Password(pwd)
	case host.PasswordPlain != "":
		auth = ssh.Password(host.PasswordPlain)
	default:
		return nil, fmt.Errorf("主机 '%s' 无可用凭据", host.Name)
	}

	cfg := &ssh.ClientConfig{
		User:            host.Username,
		Auth:            []ssh.AuthMethod{auth},
		HostKeyCallback: hkCallback,
		Timeout:         sshConnectTimeout,
	}
	addr := fmt.Sprintf("%s:%d", host.Hostname, host.Port)
	client, err := ssh.Dial("tcp", addr, cfg)
	if err != nil {
		return nil, err
	}
	sftpCli, err := sftp.NewClient(client)
	if err != nil {
		client.Close()
		return nil, err
	}
	return &sshConn{client: client, sftp: sftpCli}, nil
}

// acceptNewHostKey 复刻 OpenSSH accept-new：未知主机追加记录并放行；已知但 key 变化则拒绝（防 MITM）。
func (p *sshPool) acceptNewHostKey() (ssh.HostKeyCallback, error) {
	if err := os.MkdirAll(p.teamDir, 0o755); err != nil {
		return nil, err
	}
	if _, err := os.Stat(p.knownHostsPath); os.IsNotExist(err) {
		f, err := os.Create(p.knownHostsPath)
		if err != nil {
			return nil, err
		}
		f.Close()
	}
	known, err := knownhosts.New(p.knownHostsPath)
	if err != nil {
		return nil, err
	}
	return func(hostname string, remote net.Addr, key ssh.PublicKey) error {
		err := known(hostname, remote, key)
		if err == nil {
			return nil // 已知且匹配
		}
		var keyErr *knownhosts.KeyError
		if errors.As(err, &keyErr) && len(keyErr.Want) == 0 {
			// 未知主机 → accept-new：追加到 known_hosts
			return p.appendKnownHost(hostname, key)
		}
		return err // 已知但 key 不匹配（MITM）或其他错误
	}, nil
}

func (p *sshPool) appendKnownHost(hostname string, key ssh.PublicKey) error {
	f, err := os.OpenFile(p.knownHostsPath, os.O_APPEND|os.O_WRONLY|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	line := knownhosts.Line([]string{knownhosts.Normalize(hostname)}, key)
	_, err = f.WriteString(line + "\n")
	return err
}

func loadPrivateKey(path, passphrase string) (ssh.Signer, error) {
	pemBytes, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if passphrase != "" {
		return ssh.ParsePrivateKeyWithPassphrase(pemBytes, []byte(passphrase))
	}
	return ssh.ParsePrivateKey(pemBytes)
}

// getConn 取连接（缓存 + 存活检查 + 重连），对标 Python _get_conn。
func (p *sshPool) getConn(name string) (*sshConn, *hostConfig, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	host, err := p.getHost(name)
	if err != nil {
		return nil, nil, err
	}
	if conn := p.conns[name]; conn != nil {
		if _, err := conn.sftp.Stat(host.AllowedPrefix); err == nil {
			return conn, host, nil
		}
		closeConn(conn)
		delete(p.conns, name)
	}
	conn, err := p.connect(host)
	if err != nil {
		return nil, nil, err
	}
	p.conns[name] = conn
	return conn, host, nil
}

// —— 业务方法（返回 ok, output；上层 ssh_tools 包成 ToolResult）——

func (p *sshPool) exec(name, command string, timeout int) (bool, string) {
	if blocked := checkRemoteCommand(command); blocked != "" {
		return false, blocked
	}
	conn, _, err := p.getConn(name)
	if err != nil {
		return false, err.Error()
	}
	session, err := conn.client.NewSession()
	if err != nil {
		return false, err.Error()
	}
	defer session.Close()
	var stdout, stderr bytes.Buffer
	session.Stdout = &stdout
	session.Stderr = &stderr
	done := make(chan error, 1)
	go func() { done <- session.Run(command) }()
	var runErr error
	select {
	case runErr = <-done:
	case <-time.After(time.Duration(timeout) * time.Second):
		_ = session.Close()
		return false, "远程命令超时"
	}
	code := 0
	if runErr != nil {
		var ee *ssh.ExitError
		if errors.As(runErr, &ee) {
			code = ee.ExitStatus()
		} else {
			return false, fmt.Sprintf("远程命令失败: %v", runErr)
		}
	}
	text := decodeOutput(stdout.Bytes()) + decodeOutput(stderr.Bytes())
	if text == "" {
		text = "(无输出)"
	} else {
		text = truncateRunes(text, sshMaxOutputBytes)
	}
	if code != 0 {
		return false, fmt.Sprintf("(exit=%d) %s", code, text)
	}
	return true, text
}

func (p *sshPool) readFile(name, path string, limit int) (bool, string) {
	conn, host, err := p.getConn(name)
	if err != nil {
		return false, err.Error()
	}
	rp, err := remoteSafePath(host, path)
	if err != nil {
		return false, err.Error()
	}
	f, err := conn.sftp.Open(rp)
	if err != nil {
		return false, err.Error()
	}
	defer f.Close()
	buf := make([]byte, sshMaxOutputBytes+1)
	n, _ := f.Read(buf)
	data := buf[:n]
	text := decodeOutput(data)
	lines := strings.Split(text, "\n")
	if limit > 0 && limit < len(lines) {
		lines = append(lines[:limit:limit], fmt.Sprintf("... (还有 %d 行)", len(lines)-limit))
	}
	out := truncateRunes(strings.Join(lines, "\n"), sshMaxOutputBytes)
	if n > sshMaxOutputBytes {
		out += "\n... (内容被截断)"
	}
	return true, out
}

func (p *sshPool) writeFile(name, path, content string) (bool, string) {
	conn, host, err := p.getConn(name)
	if err != nil {
		return false, err.Error()
	}
	rp, err := remoteSafePath(host, path)
	if err != nil {
		return false, err.Error()
	}
	dir := posixDir(rp)
	if !strings.HasPrefix(dir+"/", host.AllowedPrefix) {
		return false, fmt.Sprintf("mkdir 目标 %s 越出白名单 %s", dir, host.AllowedPrefix)
	}
	if err := conn.sftp.MkdirAll(dir); err != nil {
		return false, err.Error()
	}
	f, err := conn.sftp.Create(rp)
	if err != nil {
		return false, err.Error()
	}
	defer f.Close()
	if _, err := f.Write([]byte(content)); err != nil {
		return false, err.Error()
	}
	return true, fmt.Sprintf("已写入 %d 字节到 %s:%s", utf8.RuneCountInString(content), name, rp)
}

func (p *sshPool) upload(name, localPath, remotePath string) (bool, string) {
	lp, err := pathutil.SafePath(p.workDir, localPath)
	if err != nil {
		return false, err.Error()
	}
	info, err := os.Stat(lp)
	if err != nil || info.IsDir() {
		return false, fmt.Sprintf("本地文件不存在: %s", localPath)
	}
	conn, host, err := p.getConn(name)
	if err != nil {
		return false, err.Error()
	}
	rp, err := remoteSafePath(host, remotePath)
	if err != nil {
		return false, err.Error()
	}
	if err := conn.sftp.MkdirAll(posixDir(rp)); err != nil {
		return false, err.Error()
	}
	src, err := os.Open(lp)
	if err != nil {
		return false, err.Error()
	}
	defer src.Close()
	dst, err := conn.sftp.Create(rp)
	if err != nil {
		return false, err.Error()
	}
	defer dst.Close()
	if _, err := dst.ReadFrom(src); err != nil {
		return false, err.Error()
	}
	return true, fmt.Sprintf("已上传 %d 字节 → %s:%s", info.Size(), name, rp)
}

func (p *sshPool) download(name, remotePath, localPath string) (bool, string) {
	conn, host, err := p.getConn(name)
	if err != nil {
		return false, err.Error()
	}
	rp, err := remoteSafePath(host, remotePath)
	if err != nil {
		return false, err.Error()
	}
	lp, err := pathutil.SafePath(p.workDir, localPath)
	if err != nil {
		return false, err.Error()
	}
	if err := os.MkdirAll(filepath.Dir(lp), 0o755); err != nil {
		return false, err.Error()
	}
	src, err := conn.sftp.Open(rp)
	if err != nil {
		return false, err.Error()
	}
	defer src.Close()
	dst, err := os.Create(lp)
	if err != nil {
		return false, err.Error()
	}
	defer dst.Close()
	n, err := dst.ReadFrom(src)
	if err != nil {
		return false, err.Error()
	}
	return true, fmt.Sprintf("已下载 %s:%s → %s (%d 字节)", name, rp, lp, n)
}

func posixDir(p string) string {
	i := strings.LastIndex(p, "/")
	if i <= 0 {
		return "/"
	}
	return p[:i]
}

func decodeOutput(b []byte) string {
	if utf8.Valid(b) {
		return string(b)
	}
	r := make([]rune, len(b)) // latin-1 回退（对标 Python）
	for i, c := range b {
		r[i] = rune(c)
	}
	return string(r)
}

func closeConn(c *sshConn) {
	if c.sftp != nil {
		_ = c.sftp.Close()
	}
	if c.client != nil {
		_ = c.client.Close()
	}
}

// —— 9 个 ssh 工具（对标 ssh_tools.py 的 _wrap：ok=false 时 changed 压回 false）——

func sshWrap(ok bool, output string, changed bool) *loopctl.ToolResult {
	c := changed
	if !ok {
		c = false
	}
	return &loopctl.ToolResult{Content: output, Changed: c, Done: true, Error: !ok}
}

// BackgroundSSHRunner 抽象 SSH 后台任务执行器（managers.BackgroundManager 满足）。
type BackgroundSSHRunner interface {
	RunSSH(host, command string, timeout int, execFn func(string, string, int) (bool, string)) string
}

// RegisterSSHTools 注册 ssh 工具。主 Agent 传入 BackgroundSSHRunner 时额外注册 background_ssh_exec。
func RegisterSSHTools(d *Dispatcher, workDir string, bgRunners ...BackgroundSSHRunner) {
	pool := newSSHPool(workDir)
	reg := func(name, desc string, props map[string]interface{}, run func(map[string]interface{}) *loopctl.ToolResult, required ...string) {
		d.Register(&funcTool{name: name, schema: schema(name, desc, props, required...), run: run})
	}

	reg("ssh_exec", "在已登记的远程主机执行 shell 命令。host 必须是 ssh_list_hosts 返回的 name 之一。",
		map[string]interface{}{"host": strProp(), "command": strProp(), "timeout": intProp()},
		func(in map[string]interface{}) *loopctl.ToolResult {
			host, _ := in["host"].(string)
			command, _ := in["command"].(string)
			timeout := sshExecTimeout
			if v, ok := toInt(in["timeout"]); ok {
				timeout = v
			}
			ok, out := pool.exec(host, command, timeout)
			return sshWrap(ok, out, true)
		}, "host", "command")

	reg("ssh_read", "读取远程主机文件;path 必须落在该主机 allowed_prefix 下。",
		map[string]interface{}{"host": strProp(), "path": strProp(), "limit": intProp()},
		func(in map[string]interface{}) *loopctl.ToolResult {
			host, _ := in["host"].(string)
			path, _ := in["path"].(string)
			limit, _ := toInt(in["limit"])
			ok, out := pool.readFile(host, path, limit)
			return sshWrap(ok, out, false)
		}, "host", "path")

	reg("ssh_write", "写入远程主机文件(覆盖);path 必须落在该主机 allowed_prefix 下。",
		map[string]interface{}{"host": strProp(), "path": strProp(), "content": strProp()},
		func(in map[string]interface{}) *loopctl.ToolResult {
			host, _ := in["host"].(string)
			path, _ := in["path"].(string)
			content, _ := in["content"].(string)
			ok, out := pool.writeFile(host, path, content)
			return sshWrap(ok, out, true)
		}, "host", "path", "content")

	reg("ssh_upload", "本地 -> 远程主机文件传输。",
		map[string]interface{}{"host": strProp(), "local_path": strProp(), "remote_path": strProp()},
		func(in map[string]interface{}) *loopctl.ToolResult {
			host, _ := in["host"].(string)
			lp, _ := in["local_path"].(string)
			rp, _ := in["remote_path"].(string)
			ok, out := pool.upload(host, lp, rp)
			return sshWrap(ok, out, true)
		}, "host", "local_path", "remote_path")

	reg("ssh_download", "远程主机 -> 本地文件传输。",
		map[string]interface{}{"host": strProp(), "remote_path": strProp(), "local_path": strProp()},
		func(in map[string]interface{}) *loopctl.ToolResult {
			host, _ := in["host"].(string)
			rp, _ := in["remote_path"].(string)
			lp, _ := in["local_path"].(string)
			ok, out := pool.download(host, rp, lp)
			return sshWrap(ok, out, true)
		}, "host", "remote_path", "local_path")

	reg("ssh_list_hosts", "列出当前登记的远程主机(含运行时与预登记)。",
		map[string]interface{}{},
		func(map[string]interface{}) *loopctl.ToolResult {
			return &loopctl.ToolResult{Content: pool.listHosts(), Changed: false, Done: true}
		})

	reg("ssh_add_host", "运行时注册一台密码登录的远程主机(仅内存,REPL 退出即丢)。仅在用户主动给出 IP/用户/密码时调用。密码会作为入参进入 history。",
		map[string]interface{}{
			"name": strProp(), "hostname": strProp(), "username": strProp(),
			"password": strProp(), "allowed_prefix": strProp(),
			"port": intProp(), "description": strProp(),
		},
		func(in map[string]interface{}) *loopctl.ToolResult {
			name, _ := in["name"].(string)
			hostname, _ := in["hostname"].(string)
			username, _ := in["username"].(string)
			password, _ := in["password"].(string)
			prefix, _ := in["allowed_prefix"].(string)
			port := 22
			if v, ok := toInt(in["port"]); ok {
				port = v
			}
			desc, _ := in["description"].(string)
			msg, err := pool.registerRuntimeHost(name, hostname, username, password, prefix, port, desc)
			if err != nil {
				return &loopctl.ToolResult{Content: "错误: " + err.Error(), Changed: false, Done: true, Error: true}
			}
			// 不回显密码
			return &loopctl.ToolResult{Content: msg, Changed: true, Done: true}
		}, "name", "hostname", "username", "password", "allowed_prefix")

	reg("ssh_remove_host", "删除一台运行时注册的主机。预登记 host 无法通过此工具删除。",
		map[string]interface{}{"name": strProp()},
		func(in map[string]interface{}) *loopctl.ToolResult {
			name, _ := in["name"].(string)
			return &loopctl.ToolResult{Content: pool.unregisterRuntimeHost(name), Changed: true, Done: true}
		}, "name")

	if len(bgRunners) > 0 && bgRunners[0] != nil {
		bg := bgRunners[0]
		reg("background_ssh_exec", "在已登记的远程主机后台执行长时间 shell 命令。host 必须是 ssh_list_hosts 返回的 name 之一。",
			map[string]interface{}{"host": strProp(), "command": strProp(), "timeout": intProp()},
			func(in map[string]interface{}) *loopctl.ToolResult {
				host, _ := in["host"].(string)
				command, _ := in["command"].(string)
				timeout := 600
				if v, ok := toInt(in["timeout"]); ok && v > 0 {
					timeout = v
				}
				out := bg.RunSSH(host, command, timeout, pool.exec)
				return &loopctl.ToolResult{Content: out, Changed: true, Done: true}
			}, "host", "command")
	}
}
