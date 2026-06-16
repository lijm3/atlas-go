# atlas-go 迁移进度

> Python 版 **atlas**（Anthropic Messages 协议桌面多角色 Agent 平台）→ Go 全量重写。
> 本文件记录**已完成功能**与剩余工作，作为版本控制内的进度凭据。
> 迁移方案见 Python 仓库 `docs/Go 全量迁移方案.md`（决策于 2026-06-01）。
>
> **最后更新**：2026-06-16 · P5 桌面壳落地（go-webview2 + HTTP/SSE 后端 internal/server，前端零改自包含）

## 背景与铁律

- **module `atlas`**，与 Python 仓库（`E:\AIAgent\atlas`）平级、独立维护，分支 `main`。
- **铁律：全程 `CGO_ENABLED=0`（零 cgo）**——从根上免疫 Python frozen exe 的 DLL 脆弱性（曾导致发消息即 native 自杀）。出单 exe、无外部运行时 DLL。
- **持久化与纯算法层与 Python 逐用例对拍**：同输入→同 JSON 字节输出、同 SQLite 行为；并与运行中的 Python 共用同一 `.gena.db` 交叉验证。
- **本轮范围**：后端全跑通（不含桌面壳）；仅 Windows；store 选 `modernc.org/sqlite`。

## 里程碑总览

| 里程碑 | 内容 | 状态 |
|--------|------|------|
| P0 | 脚手架 `cmd/atlas-repl` + `internal/config` | ✅ |
| P1 | 核心引擎 `loopctl`（四组件 + pyjson 字节级）+ `llm`（client + 手写 SSE） | ✅ |
| P2 | 工具系统 Tool 接口 + Dispatcher 三层白名单 + base/git/ssh 29 工具 | ✅ |
| P2尾 | 持久化 `store`（modernc.org/sqlite）+ task 5 工具 | ✅ |
| 阶段B | `compress` + `role` + TodoWrite/load_skill/compress 工具 | ✅ |
| P3 | 主循环 `agent`（四闸门）+ subagent + REPL | ✅ |
| P4 | 并发 managers：background + teammate（goroutine 替线程） | ✅ |
| 阶段E | hook 机制（11 事件接 6 处）+ read_image + background_ssh_exec | ✅ |
| P5 | 桌面壳：go-webview2 原生窗口 + HTTP/SSE 后端 `internal/server`（前端零改、同源） | ✅ |
| P6 | 打包（go:embed roles + frontend/dist + 单 exe） | ✅ REPL 与桌面壳均单 exe 自包含（embed 角色回退已端到端验证；桌面 exe 内嵌 `frontend/dist`，13MB、`CGO_ENABLED=0`、无外部运行时 DLL） |

## 已完成功能（逐子系统）

### 1. 配置 `internal/config`（对标 `config/settings.py`）
- 全标量配置项（模型、循环上限、token 预算、流式开关等）经环境变量读取。
- `.env` 两段加载（`godotenv`）：cwd 的 `.env`（override）→ exe 同目录 `.env`（不 override），复刻 Python `_load_env_files`；`sync.Once` 保证只加载一次。
- 路径常量 `WorkDir / DBPath(.gena.db) / TeamDir / SkillsDir / TranscriptDir`。

### 2. 核心引擎 `internal/loopctl`（对标 `utils/loop_control.py`）
- `LoopDetector`：基于 `(tool_name, normalized_input)` 的 MD5 指纹，捕获 N 次相同调用与 ABAB 交替模式。
- `ProgressTracker`：连续 N 轮工具结果 token 集合 Jaccard 相似度超阈值即判无进展。
- `BudgetController`：wall-clock 超时 + token 预算双闸。
- `ToolResult`：`[DONE|CHANGED|NO_CHANGE|ERROR]` 状态前缀 + `ToLLMFormat()`。
- `pyjson.PyDumps`：**字节级复刻** Python `json.dumps(sort_keys, ensure_ascii=False)`（指纹一致的前提）。

### 3. LLM 客户端 `internal/llm`（对标 `core/llm_client.py`）
- 直 POST `/v1/messages`（Anthropic Messages 协议，非 OpenAI）。
- **手写 SSE 解析**：`content_block_start/_delta/_stop` + `message_delta` 累积 `content[]` 与 `stop_reason`；`input_json_delta` 分片在 `content_block_stop` 合并 `json.loads`。
- 强制 UTF-8 解码（防网关不带 charset 导致中文乱码）；非流式/流式两分支返回结构等价。
- 已真实调通网关（`cmd/llmsmoke`）。

### 4. 工具系统 `internal/tools`（对标 `tools/`）
- `Tool` 接口（`Name()`/`Schema()`/`Run()` 绑定）+ `funcTool` 适配器：从结构上消除 Python `get_handler`/`get_tools` 漏改双改的隐患。
- `Dispatcher` + **三层白名单**（tier1 / role pack / teammate）+ `RoleProfile` 注入。
- **主 Agent（lead）可见 49 个工具**：

| 类别 | 数量 | 工具 |
|------|------|------|
| base | 5 | bash / read_file / write_file / edit_file / **read_image**（base64 + sidecar_blocks） |
| git | 17 | status/diff/log/add/commit/branch… 受控入口，永不传 `--no-verify` |
| ssh | 9 | exec/read/write/upload/download… + **background_ssh_exec**；用 `x/crypto/ssh`+`pkg/sftp` 替 paramiko |
| task（持久） | 5 | task_create / task_get / task_update / task_list / claim_task |
| task（子 Agent） | 1 | task（派 Explore / general-purpose） |
| compress | 1 | compress（主循环特例捕获 manual_compress） |
| TodoWrite | 1 | 会话内任务清单（≤20 项 / ≤1 个 in_progress） |
| load_skill | 1 | 按需加载 `skills/` 下 SKILL.md |
| background | 2 | background_run / check_background |
| teammate | 7 | spawn_teammate / list_teammates / send_message / read_inbox / broadcast / shutdown_request / idle |

- 安全：所有文件工具过 `pathutil.SafePath`（`is_relative_to(WORKDIR)` 防逃逸）；`run_bash` 黑名单（`rm -rf /` / `sudo` / `shutdown`…）。

### 5. 持久化 `internal/store`（对标 `managers/task_manager.py` + `message_bus.py`）
- `modernc.org/sqlite`（纯 Go，driver 名 `"sqlite"`），`SetMaxOpenConns(1)` 串行化 = Python 单连接 + RLock；PRAGMA `WAL + synchronous=NORMAL + foreign_keys=ON`。
- `tasks` 表：`create/get/update/list_all/list_dicts/claim/find_claimable/try_claim`；`blockedBy` 依赖；`completed` 扫描解锁下游；`deleted` 删行；JSON 输出 `indent=2` + 驼峰 `blockedBy`。
- `messages` 表：`Send / ReadInbox（原子 SELECT+DELETE）/ Broadcast`；`read_inbox` 读后清空。
- **交叉验证通过**：与运行中的 Python 共用同一 `.gena.db`，Python 写→Go 读，`blockedBy`/`extra` 字节兼容。

### 6. 压缩 `internal/compress`（对标 `utils/compression.py`）
- `EstimateTokens`：UTF-8 字节 // 3 回退（无纯 Go tiktoken，仅影响压缩触发时机，对拍放宽）。
- `Microcompact`：除最近 3 个外的旧 `tool_result` 原地置 `[cleared]`。
- `AutoCompact`：transcript 落盘 JSONL → LLM 摘要 → 失败截断兜底；`Summarizer` 接口便于 mock。

### 7. 角色子系统 `internal/role`（对标 `core/role_registry.py`）
- `yaml.v3` 解析 `roles/<name>/role.yml` → `Profile`；指针 bool 区分「未设置」与「显式 false」。
- `ToolsProfile()` 产出 `tools.RoleProfile` 注入 Dispatcher；`RenderSystemPrompt` 用 `ReplaceAll` 替占位（避免裸 `{}` 被误当占位）。
- MVP 唯一角色 `coding`（git/ssh/subagent/teammate 全开）。
- **磁盘 / embed 双路径统一**（2026-06-14）：`LoadRegistry(dir)` 经 `os.DirFS` 与 `LoadRegistryFS(fs.FS)` 共用 `loadRegistryFS` 核心；后者供单 exe 从 `//go:embed all:roles` 的 `RolesFS` 回退加载。`main.go` 按「磁盘 `WORKDIR/roles/` 存在用磁盘、否则回退 embed」接线（对齐 Python `role_registry._MEIPASS` 分支）。

### 8. 主循环 `internal/agent`（对标 `agents/main_agent.py` + `subagent.py`）
- `MainAgent.AgentLoop`：**四道闸门逐字复刻**，顺序为 max_rounds → max_tool_calls → wall_clock → [preprocess] → token_budget → [LLM] → 空响应兜底 → stop≠tool_use 退出 → per_round → loop_detector → [执行] → progress_tracker → manual_compress；每 turn 重建 detector/tracker。
- `preprocess` 四步：microcompact → token 超阈值 auto_compact → 排空 background 注入 `<background-results>` → 排空 lead 收件箱注入 `<inbox>`。
- `forceConclusion`：临时拼 `<loop-guard>`（**不进 history**）、禁工具、max_tokens 1200；空响应重试 ×2。
- `RunSubagent`：Explore（bash+read_file 只读）/ general-purpose（+write_file+edit_file），30 轮硬上限，无 loop/progress/budget 防护——经 `CoreTools` 精确白名单复用已实现工具。
- 循环依赖经接口注入解耦：`SubagentRunner` / `BackgroundRunner` / `TeammateController`（tools 侧）、`llmCaller` / `BackgroundDrainer`（agent 侧）、`compress.Summarizer`。

### 9. 并发 managers `internal/managers`（对标 `managers/background_manager.py` + `teammate_manager.py`）
- `BackgroundManager`：**goroutine + buffered channel 替 `threading.Thread` + `Queue`**；`Run/Check/Drain`；实现 `BackgroundDrainer`+`BackgroundRunner` 两接口接回主循环 preprocess。
- `TeammateManager`：每队友一 goroutine，「工作（≤50 轮）+ 空闲（轮询）」状态机；`context.Context` 优雅关闭 + `shutdown_request` 检测；`FindClaimable`+`TryClaim` 原子自动认领 `pending && !owner && blockedBy==[]`；压缩后身份重注入。
- **队友自动认领端到端测试通过**（mock LLM）。

### 10. REPL 入口 `cmd/atlas-repl`
- 装配 store/role/dispatcher/managers/MainAgent；斜杠命令 `/help /tasks /inbox /team /role /compact`。
- **真实对话冒烟通过**：claude-haiku 模型，`/help` → LLM 调 `task_create` → 持久化 → Python 读回，端到端链路打通。

### 11. 钩子机制 `internal/hook`（对标 `managers/hook_manager.py`）
- **11 事件**：`SessionStart / PreToolUse / PostToolUse / UserPromptSubmit / Stop / SessionEnd / SubagentStop / PreCompact / LLMRequest / LLMResponse / GuardTriggered`。
- 协议复刻：`os/exec` 跑钩子命令（Windows 走 `cmd /c` 原始 CmdLine passthrough，对齐 Python `shell=True`）；exit `0`(结构化 stdout：updatedInput/additionalContext/permissionDecision) / `1`(阻断，仅 PreToolUse·UserPromptSubmit；其余降级注入) / `2`(stderr 注入) / 其它按 0。
- 启用门：`.claude/.claude_trusted`（或 `sdk_mode`）受信 + `.claude/hooks.json`（回退 `.hooks.json`）至少注册一个事件；任一不满足**零开销静默跳过**。
- env 注入按事件分组（`HOOK_EVENT / HOOK_AGENT_ROLE / HOOK_TOOL_* / HOOK_ROUND / HOOK_CALL_INDEX / HOOK_OUTPUT_STATUS / HOOK_LLM_* / HOOK_GUARD_*` 等），值上限 `HOOK_ENV_VALUE_MAX`。
- 超时默认 30s、`SessionEnd` 1.5s；Windows 超时只杀 shell、孤儿持有管道写端时放弃输出收尾（不阻塞退出）。全局实例 `SetCurrentHookManager`+`FireHook` 供 llm/compress 等跨模块触发。
- **接入 6 处**：main_agent（PreToolUse/PostToolUse 带 round+call_index、GuardTriggered）、subagent（同前 + SubagentStop）、teammate（SessionStart + 工具钩子）、repl（SessionStart/UserPromptSubmit 可阻断/Stop/SessionEnd）、llm_client（LLMRequest/LLMResponse 仅成功路径）、compress（PreCompact 落盘+摘要之前）。
- 阻断的工具调用**仍计入** `MAX_TOOL_CALLS` / `LoopDetector`（记录与计数在 executeTools 之前，防钩子绕过 loop guard）。
- **对拍要点**：`ExtractToolStatus` 优先级 `done>error>changed>NO_CHANGE` 与 Python `_extract_status` 一致；`guardMetric` 8 类分类对拍 `_classify_guard_reason`；HOOK_ROUND lead/subagent/teammate 均传 1-based（对齐 Python `rounds`/`sub_call_llm`/`round_idx`）。
- **有意偏离**：`HOOK_CWD` 在所有事件发射（对齐 Python CLAUDE.md「公共变量」契约），而 Python 实现仅 SessionStart 发射——后者是 Python 偏离自身文档的 latent bug，Go 不复制。
- 端到端验证：`hook_test.go`（trustedWorkdir + hooks.json + dumpenv 覆盖 env 注入/exit 码/matcher/阻断/结构化 stdout/信任门/超时）+ REPL 实跑（SessionStart 钩子写 marker `SessionStart-lead` 确认接线 + env 注入）。

### 12. 图片 `internal/imageutil`（对标 `utils/image_utils.py`）
- `FileToImageBlock`：`safe_path` 限工作区内 → MIN(100B)/MAX(5MB) 边界 → base64 → Anthropic image block `{type:image,source:{type:base64,media_type,data}}`；白名单 png/jpeg/webp/gif。
- `read_image` 工具把 image block 放进 `ToolResult.Metadata["sidecar_blocks"]`，由 main_agent/subagent 在 tool_result 同级追加（对齐 Python `_execute_tools`）；Explore/general 子 Agent 均放行（对齐 Python subagent）。

### 13. 桌面壳后端 `internal/server`（对标 Python `atlas/api/`）
- **同源 HTTP/SSE 后端**，复用 P0-E 全部已实现的 managers/store/dispatcher/主循环，套一层与 Python `atlas/api/` 路由逐一对齐的 API + SSE：`GET /health`、`GET /roles`、`POST /chat/session`、`GET /chat/sessions`、`PATCH /chat/session/{sid}/llm`、`POST /chat?session=`、`GET /events?session=`、`GET|POST /tasks`、`PATCH|DELETE /tasks/{tid}`、`GET /roles/{name}/templates`、`/assets/*` 静态 + SPA 回退 `GET /`。
- `Runtime`（对标 `AtlasRuntime`）：store/dispatcher/managers/hook/角色进程内共享；`NewRuntime` 装配顺序与 `cmd/atlas-repl` 一致。每会话各构 `MainAgent`（独立 history），复用共享依赖。
- `ChatSession` + `SessionRegistry`（对标 `session.py`）：12 位 hex 会话 id、`busy` 锁挡同会话并发提交（409）、懒构造 agent、`Overrides` 与 `MainAgent.SessionOverrides` 共享 map 引用（PATCH llm 下一轮即生效）、2048 buffered channel 做 SSE 队列（满则非阻塞丢弃）。
- **6 个 SSE 事件**逐字段对齐前端 `App.svelte`：`user_message`/`assistant_token`(流式 text_delta)/`tool_call`(执行前)/`tool_result`(执行后,含 status/output[:4000]/duration_ms)/`agent_done`(finally 统一收尾)/`agent_error`。事件发射接在 `MainAgent`（`EventEmitter` 回调 + `agent_done` defer）与 `chat.go`（user_message/panic→agent_error）。
- **per-会话 model + workspace 覆盖**（对齐 Python §8.6.5）：`model` 经 `llmOpts` 注入下一轮 `CallAPI`；`workspace` 经 `MainAgent.effectiveSystemPrompt`/`Runtime.RenderSysPromptFor` 用该目录重渲染 system prompt（对齐 `_effective_system_prompt`），PATCH 时校验 `is_dir`→否则 400、存绝对路径。
- `writeJSON`/`writeSSE` 均 `SetEscapeHTML(false)`，保留中文原文（对齐 `ensure_ascii=False`）。
- **有意 MVP 偏离**：workspace 仅注入 system prompt 的 workdir 行、工具实际执行 cwd 仍走 `WORKDIR`（与 Python MVP 一致）；前端 PyWebView 菜单事件 `atlas:about`/`atlas:reveal-workdir` 在 webview2 下不触发（无原生菜单，待 Phase B）。
- **端到端测试 `server_test.go`**（httptest）：/health、/roles 含内嵌 coding、**内嵌 frontend/dist 实测 serve**（index.html + assets/*.js + SPA 回退）、会话生命周期（建/列/坏角色 400）、PATCH llm（model 设清 + workspace 400/绝对路径 + 未知会话 404）、tasks CRUD、templates、SSE（未知 404 + hello 事件）、workspace 重渲染器。

### 14. 桌面壳入口 `cmd/atlas-desktop`（对标 Python `atlas/desktop.py`，`//go:build windows`）
- **同进程双角色**：后台 goroutine 跑 `http.ListenAndServe(127.0.0.1:<随机端口>)`，主线程 `runtime.LockOSThread` + go-webview2（**纯 Go、零 cgo**）起原生窗口 Navigate 到 `http://127.0.0.1:<port>/`。
- `pickFreePort`（OS 分配回环空闲端口，防外部可达）→ `waitBackendReady` 轮询 `/health`（`Transport{Proxy:nil}` 绕过 `HTTP_PROXY`，防 Clash/V2Ray 把回环请求送进代理）→ 起窗。
- `windowsgui`（`-H=windowsgui`）无 console，`log` 同写 stderr + `WORKDIR/atlas.log` 便于排查。
- Go 全程 `CGO_ENABLED=0` 后，Python `desktop.py` 的 OpenSSL DLL 劫持自检 / faulthandler native 崩溃捕获 / `_MEIPASS` 资源回退 / 防闪退 `input()` **整套删除**——单 exe 无外部运行时 DLL、native 不自杀。
- **外部前置依赖**：Microsoft Edge WebView2 Runtime（Win10+/11 通常自带）；缺失时 `NewWithOptions` 返回 nil，已 `log.Fatal` 给出提示。

## 外部依赖（全纯 Go，零 cgo 保持）

| 依赖 | 用途 |
|------|------|
| `github.com/joho/godotenv` | `.env` 加载 |
| `modernc.org/sqlite` | 纯 Go SQLite（task/bus 持久化） |
| `gopkg.in/yaml.v3` | 解析 role.yml |
| `golang.org/x/crypto` | ssh 客户端 |
| `github.com/pkg/sftp` | ssh 文件传输 |
| `github.com/jchv/go-webview2` | 桌面壳原生窗口（纯 Go 调用 WebView2 COM，零 cgo） |

## 测试与验证状态

- `CGO_ENABLED=0 go test ./...`：**13 个内部包全绿**（loopctl/llm/tools/config/store/compress/role/agent/managers/hook/**server** 等）。
- 单测覆盖：四闸门触发轮次、pyjson 字节级、SSE 解析、store CRUD + 依赖解锁、白名单、自动认领、压缩三函数、hook 全协议（env/exit 码/阻断/结构化 stdout/信任门/超时）、guardMetric 分类、background_ssh_exec 注册、subagent read_image 放行、**桌面壳后端全路由契约 + 内嵌前端实测 serve + SSE hello + workspace 重渲染**等。
- 交叉验证：与运行中 Python 共用 `.gena.db`（store 层字节兼容）。
- 真实冒烟：atlas-repl + claude-haiku 端到端对话 + bash 工具调用 + 持久化；REPL SessionStart 钩子端到端触发（marker `SessionStart-lead`）。
- 零 cgo 复验：`atlas-repl.exe` 单 exe，无外部运行时 DLL。

## 剩余工作

1. **ssh 真机端到端验证**（单测仅覆盖黑名单 / 路径白名单 / host 注册；`background_ssh_exec` 已注册但真机未验）。
2. **桌面壳开窗路径手验**（HTTP 后端层已被 httptest 全覆盖；但 webview2 实际开窗 + 加载前端 + 发消息跑通需在装有 WebView2 Runtime 的目标机交互验证——属固有交互式步骤）。
3. **Phase B 增强**（非迁移阻塞）：workspace 真实切换工具 cwd、PyWebView 原生菜单等价物（about/reveal-workdir）、会话 history 持久化到 SQLite、`/llm/models` 动态模型表。

> **已完成**：~~P5 桌面壳~~（2026-06-16）——`internal/server`（Runtime/SessionRegistry/ChatSession + 全路由 + 6 SSE 事件 + per-会话 model/workspace 覆盖）对齐 Python `atlas/api/`；`cmd/atlas-desktop` 用 go-webview2（零 cgo）起原生窗口指向同源 HTTP 后端。前端**零改**复用 Python 仓库 Svelte 构建产物（`frontend/dist` 随仓库提交作 `//go:embed` 输入）。`main_agent.go` 接入 `EventEmitter`（assistant_token/tool_call/tool_result/agent_done）+ `effectiveSystemPrompt`（workspace 覆盖重渲染）。`atlas-desktop.exe` 13MB、`CGO_ENABLED=0`、单 exe 自包含。新增 `server_test.go`（httptest 全路由契约 + 内嵌前端实测 serve）+ `effectiveSystemPrompt` 单测。
>
> **已完成**：~~P6 embed 回退接线~~（2026-06-14）——`role.go` 新增 `LoadRegistryFS(fs.FS)`，磁盘与 embed 两路径统一走 `loadRegistryFS`；`main.go` 按「磁盘 `WORKDIR/roles/` 存在用磁盘、否则回退 `atlas.RolesFS`」接线（对齐 Python `_MEIPASS`）。REPL 单 exe（18MB，`CGO_ENABLED=0`）在无 `roles/` 目录端到端验证通过：日志「磁盘无 roles/，已回退编译期内嵌角色」+ 成功加载 coding / 49 工具。新增 `fstest` 单测 + 根包 embed 端到端测试。

## 提交链

```
9fffc8e 添加迁移进度文档 PROGRESS.md
200f329 实现并发 managers：background + teammate（阶段 D 主体，P4）
3d1ca08 实现主循环 + subagent + REPL（阶段 C，P3 集成核心）
2b9e11b 实现 compress / role / 剩余 tier1 工具（阶段 B）
25d50ce 实现 .env 加载、SQLite 持久化与 task 工具（config 收尾 + P2尾）
d6b8e26 初始化 atlas-go 仓库，固化 P0-P2 迁移成果
```
