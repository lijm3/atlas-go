// Package config 负责从环境变量读取 atlas 的运行时配置。
// 对标 Python 版 config/settings.py —— 含 .env 文件加载（cwd → exe 同目录两段式）
// 与基于 WORKDIR 的运行时目录常量。
package config

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/joho/godotenv"
)

// Config 汇总所有运行时配置项（对标 Python config/settings.py 的全部标量参数）。
type Config struct {
	// ---- LLM 网关（Anthropic Messages 协议兼容的第三方网关）----
	AuthToken      string // ANTHROPIC_AUTH_TOKEN —— 必填，同时作 Bearer 与 x-api-key
	BaseURL        string // ANTHROPIC_BASE_URL —— 请求路径固定为 {base}/v1/messages
	ModelName      string // MODEL_NAME
	MaxTokens      int    // MAX_TOKENS —— 单次请求 max_tokens
	RequestTimeout int    // REQUEST_TIMEOUT —— HTTP 超时（秒）
	LLMStream      bool   // LLM_STREAM —— 是否走 SSE 流式
	StreamPrint    bool   // LLM_STREAM_PRINT —— 流式时把增量直接打到 stdout

	// ---- 循环控制硬上限（四道闸门之一）----
	MaxAgentRounds       int // MAX_AGENT_ROUNDS
	MaxToolCalls         int // MAX_TOOL_CALLS
	MaxToolCallsPerRound int // MAX_TOOL_CALLS_PER_ROUND

	// ---- 重复调用检测（LoopDetector 参数）----
	LoopDetectionWindow    int // LOOP_DETECTION_WINDOW
	LoopDetectionThreshold int // LOOP_DETECTION_THRESHOLD

	// ---- 无进展检测（ProgressTracker 参数）----
	ProgressWindow              int     // PROGRESS_WINDOW
	ProgressSimilarityThreshold float64 // PROGRESS_SIMILARITY_THRESHOLD

	// ---- 预算控制 ----
	WallClockTimeout int // WALL_CLOCK_TIMEOUT（秒）
	TokenBudget      int // TOKEN_BUDGET
	TokenThreshold   int // TOKEN_THRESHOLD —— 超过即触发 auto_compact

	// ---- 队友 / 调度 ----
	PollInterval int // POLL_INTERVAL —— 空闲轮询间隔（秒）
	IdleTimeout  int // IDLE_TIMEOUT —— 空闲超时（秒）

	// ---- 运行时工作目录与派生路径（对标 Python settings.py 的 WORKDIR 及目录常量）----
	WorkDir       string // WORKDIR = cwd（运行时决定，故必须在仓库根执行）
	DBPath        string // WORKDIR/.gena.db —— TaskManager + MessageBus 共用的 SQLite 单库
	TeamDir       string // WORKDIR/.team —— 队友配置目录
	SkillsDir     string // WORKDIR/skills —— 技能文档目录
	TranscriptDir string // WORKDIR/.transcripts —— auto_compact 历史快照
}

// Load 从环境变量构造 Config，缺省值与 Python 版保持一致。
// 首次调用会先加载 .env（envOnce 保证全程仅一次，对标 Python import 期的副作用）。
func Load() *Config {
	envOnce.Do(loadEnvFiles)
	wd, _ := os.Getwd()
	return &Config{
		AuthToken:      getEnvStr("ANTHROPIC_AUTH_TOKEN", ""),
		BaseURL:        getEnvStr("ANTHROPIC_BASE_URL", "https://cngpt.net"),
		ModelName:      getEnvStr("MODEL_NAME", "gpt-5.4"),
		MaxTokens:      getEnvInt("MAX_TOKENS", 8000),
		RequestTimeout: getEnvInt("REQUEST_TIMEOUT", 60),
		LLMStream:      getEnvBool("LLM_STREAM", true),
		StreamPrint:    getEnvBool("LLM_STREAM_PRINT", false),

		MaxAgentRounds:       getEnvInt("MAX_AGENT_ROUNDS", 12),
		MaxToolCalls:         getEnvInt("MAX_TOOL_CALLS", 30),
		MaxToolCallsPerRound: getEnvInt("MAX_TOOL_CALLS_PER_ROUND", 5),

		LoopDetectionWindow:    getEnvInt("LOOP_DETECTION_WINDOW", 3),
		LoopDetectionThreshold: getEnvInt("LOOP_DETECTION_THRESHOLD", 2),

		ProgressWindow:              getEnvInt("PROGRESS_WINDOW", 3),
		ProgressSimilarityThreshold: getEnvFloat("PROGRESS_SIMILARITY_THRESHOLD", 0.9),

		WallClockTimeout: getEnvInt("WALL_CLOCK_TIMEOUT", 60),
		TokenBudget:      getEnvInt("TOKEN_BUDGET", 150000),
		TokenThreshold:   getEnvInt("TOKEN_THRESHOLD", 100000),

		PollInterval: getEnvInt("POLL_INTERVAL", 5),
		IdleTimeout:  getEnvInt("IDLE_TIMEOUT", 60),

		WorkDir:       wd,
		DBPath:        filepath.Join(wd, ".gena.db"),
		TeamDir:       filepath.Join(wd, ".team"),
		SkillsDir:     filepath.Join(wd, "skills"),
		TranscriptDir: filepath.Join(wd, ".transcripts"),
	}
}

// envOnce 保证 .env 只加载一次（对标 Python import 期 _load_env_files() 仅执行一次）。
var envOnce sync.Once

// loadEnvFiles 复刻 Python config/settings.py::_load_env_files：
//
//	① cwd 的 .env 优先，覆盖已有环境变量（override=True → godotenv.Overload）；
//	② exe 同目录的 .env 兜底，不覆盖已存在的（override=False → godotenv.Load）。
//
// Go 单二进制没有 sys.frozen 概念，exe 同目录始终尝试一次（方案 §4.1：统一用
// os.Executable() 求 exe 目录，frozen 的整套 _MEIPASS/兜底随之消失）。
// 文件不存在时 godotenv 返回 error，直接忽略——.env 是可选的。
func loadEnvFiles() {
	_ = godotenv.Overload(".env")
	if exe, err := os.Executable(); err == nil {
		envPath := filepath.Join(filepath.Dir(exe), ".env")
		if _, statErr := os.Stat(envPath); statErr == nil {
			_ = godotenv.Load(envPath)
		}
	}
}

// getEnvStr 读取字符串环境变量，不存在时返回默认值。
func getEnvStr(key, def string) string {
	if v, ok := os.LookupEnv(key); ok {
		return v
	}
	return def
}

// getEnvInt 读取整型环境变量，解析失败或不存在时返回默认值。
func getEnvInt(key string, def int) int {
	if v, ok := os.LookupEnv(key); ok {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return def
}

// getEnvFloat 读取浮点环境变量，解析失败或不存在时返回默认值。
func getEnvFloat(key string, def float64) float64 {
	if v, ok := os.LookupEnv(key); ok {
		if f, err := strconv.ParseFloat(v, 64); err == nil {
			return f
		}
	}
	return def
}

// getEnvBool 复刻 Python 的 os.environ.get(...).lower() in ("1","true","yes")：
// 仅当值（小写）为 1/true/yes 时为真，其余任何值为假；未设置则返回默认值。
// 注意不能用 strconv.ParseBool —— 它不接受 "yes"，会与 Python 行为不一致。
func getEnvBool(key string, def bool) bool {
	v, ok := os.LookupEnv(key)
	if !ok {
		return def
	}
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes":
		return true
	default:
		return false
	}
}
