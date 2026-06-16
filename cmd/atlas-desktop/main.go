//go:build windows

// 命令 atlas-desktop 是 atlas 桌面壳入口（对标 Python atlas/desktop.py）。
//
// 同进程双角色：后台 goroutine 跑 HTTP/SSE 后端（internal/server），主线程用零 cgo 的
// go-webview2 起原生窗口指向 127.0.0.1:<随机端口>/。Go 全程 CGO_ENABLED=0 后，Python 版
// desktop.py 里那一大套——OpenSSL DLL 劫持自检 / faulthandler native 崩溃捕获 / _MEIPASS
// 资源回退 / 防闪退 input()——统统不需要：单 exe 无外部运行时 DLL、native 不会自杀。
package main

import (
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/jchv/go-webview2"

	"atlas/internal/config"
	"atlas/internal/server"
)

func main() {
	cfg := config.Load()

	// 运行时目录（对齐 REPL 与 Python _initialize_workdir）
	for _, d := range []string{cfg.TeamDir, cfg.SkillsDir, cfg.TranscriptDir} {
		_ = os.MkdirAll(d, 0o755)
	}
	setupLogFile(cfg) // GUI（-H windowsgui）无 console，同步写一份 atlas.log 便于排查

	if cfg.AuthToken == "" {
		// 不阻止起窗（窗口能开、Welcome 可见）；发消息时 LLM 调用失败会经 SSE agent_error 暴露。
		log.Println("[atlas] 警告：ANTHROPIC_AUTH_TOKEN 未配置，发送消息会失败，请在 .env 填写后重启")
	}

	rt, err := server.NewRuntime(cfg)
	if err != nil {
		log.Fatalf("[atlas] 初始化运行时失败: %v", err)
	}
	srv, err := server.New(rt)
	if err != nil {
		log.Fatalf("[atlas] 装配 HTTP 服务失败: %v", err)
	}

	port, err := pickFreePort()
	if err != nil {
		log.Fatalf("[atlas] 无法分配端口: %v", err)
	}
	addr := fmt.Sprintf("127.0.0.1:%d", port)
	go func() {
		if serr := http.ListenAndServe(addr, srv.Handler()); serr != nil {
			log.Fatalf("[atlas] HTTP 服务退出: %v", serr)
		}
	}()

	base := "http://" + addr
	if !waitBackendReady(base) {
		log.Fatalf("[atlas] 后端 8s 内未就绪，放弃启动窗口。base=%s", base)
	}
	log.Printf("[atlas] 后端已就绪 → %s", base)

	// webview 必须在主线程（Windows EdgeWebView2 的消息循环要求跑在创建它的线程）
	runtime.LockOSThread()
	w := webview2.NewWithOptions(webview2.WebViewOptions{
		AutoFocus: true,
		WindowOptions: webview2.WindowOptions{
			Title:  "atlas — Coding Agent (BETA)",
			Width:  1280,
			Height: 820,
			Center: true,
		},
	})
	if w == nil {
		log.Fatal("[atlas] 无法创建 webview 窗口——请确认已安装 Microsoft Edge WebView2 Runtime（Win10+/11 通常自带）。")
	}
	defer w.Destroy()
	w.SetSize(960, 640, webview2.HintMin) // 最小尺寸，对齐 Python min_size=(960,640)
	w.Navigate(base + "/")
	w.Run() // 阻塞主线程直到窗口关闭
}

// pickFreePort 让 OS 在 127.0.0.1 上分配一个空闲端口（绑回环防外部可达，对齐 Python _pick_free_port）。
func pickFreePort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}

// waitBackendReady 轮询 /health 直到 200 或 8s 超时。用 Proxy:nil 的 client 直连回环，绕过
// HTTP_PROXY——用户可能装 Clash/V2Ray，HTTP_PROXY=127.0.0.1:7890 会把回环请求也送进代理返
// 502（对标 Python 用 stdlib http.client 直连；见 memory local-loopback-bypass-proxy）。
func waitBackendReady(base string) bool {
	client := &http.Client{
		Timeout:   300 * time.Millisecond,
		Transport: &http.Transport{Proxy: nil},
	}
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		resp, err := client.Get(base + "/health")
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return true
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	return false
}

// setupLogFile 让 log 同时写 stderr（开发期 console）与 WORKDIR/atlas.log（GUI 模式排查用）。
func setupLogFile(cfg *config.Config) {
	f, err := os.OpenFile(filepath.Join(cfg.WorkDir, "atlas.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return
	}
	log.SetOutput(io.MultiWriter(os.Stderr, f))
}
