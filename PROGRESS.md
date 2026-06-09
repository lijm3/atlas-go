# atlas-go 迁移进度

> Python 版 **atlas**（Anthropic Messages 协议桌面多角色 Agent 平台）→ Go 全量重写。
> 本文件记录**已完成功能**与剩余工作，作为版本控制内的进度凭据。
> 迁移方案见 Python 仓库 `docs/Go 全量迁移方案.md`（决策于 2026-06-01）。
>
> **最后更新**：2026-06-09 · 对应提交 `200f329`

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
| P4 | 并发 managers：background + teammate（goroutine 替线程） | ✅（核心，hook 待补） |
| P5 | 桌面壳（Wails / HTTP-SSE） | ❌ 后续 |
| P6 | 打包（go:embed roles + 单 exe） | ❌ 后续 |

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
- **主 Agent（lead）可见 46 个工具**：

| 类别 | 数量 | 工具 |
|------|------|------|
| base | 4 | bash / read_file / write_file / edit_file |
| git | 17 | status/diff/log/add/commit/branch… 受控入口，永不传 `--no-verify` |
| ssh | 8 | exec/read/write/upload/download… 用 `x/crypto/ssh`+`pkg/sftp` 替 paramiko |
| task（持久） | 5 | task_create / task_get / task_update / task_list / claim_task |
| task（子 Agent） | 1 | task（派 Explore / general-purpose） |
| compress | 1 | compress（主循环特例捕获 manual_compress） |
| TodoWrite | 1 | 会话内任务清单（≤20 项 / ≤1 个 in_progress） |
| load_skill | 1 | 按需加载 `skills/` 下 SKILL.md |
| background | 2 | background_run / check_background |
| teammate | 6 | spawn_teammate / list_teammates / send_message / read_inbox / broadcast / shutdown_request |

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

## 外部依赖（全纯 Go，零 cgo 保持）

| 依赖 | 用途 |
|------|------|
| `github.com/joho/godotenv` | `.env` 加载 |
| `modernc.org/sqlite` | 纯 Go SQLite（task/bus 持久化） |
| `gopkg.in/yaml.v3` | 解析 role.yml |
| `golang.org/x/crypto` | ssh 客户端 |
| `github.com/pkg/sftp` | ssh 文件传输 |

## 测试与验证状态

- `CGO_ENABLED=0 go test ./...`：**11 个内部包全绿**（loopctl/llm/tools/config/store/compress/role/agent/managers 等）。
- 单测覆盖：四闸门触发轮次、pyjson 字节级、SSE 解析、store CRUD + 依赖解锁、白名单、自动认领、压缩三函数等。
- 交叉验证：与运行中 Python 共用 `.gena.db`（store 层字节兼容）。
- 真实冒烟：atlas-repl + claude-haiku 端到端对话 + 工具调用 + 持久化。
- 零 cgo 复验：`atlas-repl.exe` 单 exe，无外部运行时 DLL。

## 剩余工作

1. **hook 机制**（11 事件 + `os/exec` 协议 + `HOOK_*` env + exit 0/1/2）——接入 main_agent / subagent / teammate / repl / llm / compress 六处；独立子系统，接入三处稳定循环有回归风险，宜专门做。
2. **read_image**（依赖 image_utils，`base.go` 已标 TODO）。
3. **ssh 真机端到端验证**（单测仅覆盖黑名单 / 路径白名单 / host 注册）。
4. **P5 桌面壳**（Wails，定 HTTP/SSE 前端零改架构，最大不确定性）。
5. **P6 打包**（`//go:embed roles` 消除 _MEIPASS、单 exe）。

## 提交链

```
200f329 实现并发 managers：background + teammate（阶段 D 主体，P4）
3d1ca08 实现主循环 + subagent + REPL（阶段 C，P3 集成核心）
2b9e11b 实现 compress / role / 剩余 tier1 工具（阶段 B）
25d50ce 实现 .env 加载、SQLite 持久化与 task 工具（config 收尾 + P2尾）
d6b8e26 初始化 atlas-go 仓库，固化 P0-P2 迁移成果
```
