---
name: agenthub-operator
description: 驱动 AgentHub CLI（agenthub）的统一操作技能：检测目标 Agent 平台环境、检索与登记 Git 资产来源、执行受控的 install/update/remove/rollback、检查治理与漂移、按单次授权执行 workflow、恢复未完成操作。当用户提到 agenthub / AgentHub、要把 skill / MCP / rule / prompt / workflow 安装或更新到 WorkBuddy / Trae(CN) / CodeBuddy / Codex / DSH、要查询已安装资产或工作区状态、要回滚安装、要跑治理检查或工作流时使用。AgentHub 是控制平面，本技能只负责调用与协调，不实现新的 Agent 能力。
---

# agenthub-operator

## 1. 名称与定位

| 项 | 值 |
|---|---|
| 技能名 | `agenthub-operator` |
| 适用对象 | 能执行本地命令、解析 JSON 的 AI 助手 / 自动化脚本 |
| 适配版本 | `agenthub >= 0.2.0`，`schema_version = 1`（启动先执行 `agenthub version --output json` 校验） |
| 定位 | AgentHub 是个人 AI 工作区的资产与工作流**控制平面**（CLI 优先），不是 Agent、不做编排、不替代 Git / UFG / Spec Kit。本技能负责**调用、协调、管理**，不代理其领域逻辑 |

## 2. 用途

覆盖三类能力：

1. **调用（Invoke）**：把用户的自然语言意图映射为确定的 `agenthub` 命令，统一 `--output json` 调用、统一解析信封、统一回报。
2. **协调（Coordinate）**：协调 agenthub 管理的**平台环境**（WorkBuddy / Trae CN / Trae / CodeBuddy / Codex / DSH）、**资产**（skill / mcp / rule / prompt / agent_profile / workflow / template / script）、**项目**、**来源**、**安装记录**、**操作事务**与 **workflow 执行器**之间的多步流程。
3. **管理（Manage）**：安全地执行写操作（add / update / remove / rollback / recover / workflow run），并在每次改动后验证状态与治理结果。

**非职责**（不得越界）：

- 不编写 / 修改资产内容本身（那是来源仓库或用户的事）。
- 不绕过 agenthub 直接改数据库 `agenthub.db`、边车文件、Agent 平台 `mcp.json` 或技能目录。
- 不把 `agenthub` 当成 LLM 或代码生成器。

## 3. 触发条件

**应触发**（用户输入包含下列任一意图，或明确提到 `agenthub` / `AgentHub`）：

- 「把 xxx skill / MCP / workflow 装到 WorkBuddy / Trae / CodeBuddy / Codex / DSH」「更新某个已装资产」「卸载 / 恢复 / 回滚某个安装」
- 「查一下已安装资产 / 资产库 / 工作区状态 / 环境体检 / 治理检查 / 漂移」
- 「运行 / 登记某个 workflow」「执行一次外部工作流命令」
- 「添加一个 Git 资产来源 / 同步资产 / 信任来源 / 登记项目」
- 「帮我把这个仓库的资产装到本机」「看看哪些 Agent 平台已被识别」

**不触发**：

- 只讨论 AgentHub 产品设计、代码实现、Issue 或文档本身（此时是软件工程任务，不是操作 CLI）。
- 用户明确要求手工编辑文件 / 直接操作 Agent 配置（此时应说明会绕过托管与漂移检查的风险，并建议改用 agenthub）。
- 与本机 agenthub 工作区无关的一次性命令。

**开始前自检**（任一失败即停止并回报，不要猜）：

```powershell
agenthub version --output json     # 确认命令存在、版本 >= 0.2.0
agenthub workspace info --output json   # 确认工作区与 config_source; 未初始化则先提示 agenthub init
agenthub status --output json      # 了解现有安装 / 未完成操作 / 治理概况
```

- 命令不存在（`CommandNotFoundException`）：不要反复重试，提示用户安装 CLI（仓库 `scripts/install-cli.ps1` 或加入 PATH），并说明当前窗口可能是旧环境（需新开终端 / 重启父宿主）。
- 未初始化（`CONFIG_INVALID` / 缺配置文件）：只可在用户同意后执行 `agenthub init`；局部试验用 `agenthub --config <tmp>\config.yaml init` 隔离，不动 `~/.agenthub`。
- `operation list` 出现非终态（`planned / staged / applied / recovery_required`）操作：先停下报告并建议 `agenthub operation recover --dry-run`，不要在未收敛前继续写操作。

## 4. 输入参数

### 4.1 调用参数（技能对外契约）

| 参数 | 类型 | 必填 | 默认 | 说明 |
|---|---|---|---|---|
| `intent` | enum | 是 | — | `status` \| `search` \| `add` \| `update` \| `remove` \| `rollback` \| `install` \| `uninstall` \| `env` \| `doctor` \| `governance` \| `workflow_list` \| `workflow_run` \| `recover` \| `source` \| `project` \| `operation_info` \| `installation_info` |
| `target` | string | 视意图 | — | 资产 ID 或 Git URL（`add` 用） |
| `source` | string | 否 | 已安装来源/自动派生 | 来源 ID；多源同 ID 时必填（否则 `ASSET_SOURCE_AMBIGUOUS`） |
| `agent` | enum | 否 | 自动探测 | `workbuddy` \| `trae-cn` \| `trae` \| `codebuddy` \| `codex` \| `dsh`；解析顺序 `--target` > `defaults.agent` > 自动探测优先级 `workbuddy > trae-cn > trae > codebuddy > codex > dsh` |
| `scope` | enum | 否 | `global` | `global` \| `project` |
| `project` | string | `scope=project` 必填 | — | 已登记项目的路径或项目 ID（未登记先 `project add`） |
| `version` | semver | 否 | 最新 | 仅 `add/update/install` |
| `args` | string[] | 否 | `[]` | 仅 `workflow_run`，逐个映射为 `--arg` |
| `operation_id` | string | 否 | — | `rollback --to-operation` / `operation_info` 用 |
| `digest` | string | `workflow_run` 授权必填 | — | 仅来自同一次 dry-run 的 `command_digest`，不得手写 |
| `dry_run` | bool | 否 | 写操作默认先 `true` | 预演只输出计划，不写盘 |
| `grants` | object | 否 | 全 `false` | 见 §8 权限边界：`grant_yes` / `grant_trust` / `grant_confirm` / `grant_execute` / `grant_force_take_ownership` |
| `format` | enum | 否 | `json` | 固定 `json` 解析；给用户的文本由本技能渲染 |

### 4.2 权限授权（必须来自用户，禁止自行推断）

`grants` 的每一项都必须有**本轮对话中用户明确表达**支撑，且授权与目标绑定（例如 `grant_execute` 绑定 `workflow_run` 的 `digest`）。缺少授权时只能输出计划并询问，不得默认放行；`--yes` 不等于 `grant_trust`。

## 5. 输出格式

### 5.1 调用约定

- 一律使用 `agenthub … --output json`，解析统一信封（不要解析人类可读文本）：

```json
{
  "schema_version": 1,
  "ok": true,
  "command": "asset.install",
  "data": { },
  "warnings": [],
  "error": null
}
```

- 失败时 `ok=false`，`error = { code, message, exit_code, details, hints? }`；文本模式对应 `error:` / `details:` / `hint:` 行。退出码是权威判据（见 §9）。
- 需要人读的命令（`asset source list`、`env list`、`workflow list` 等）也走 JSON，再由本技能渲染成表格 / 清单。

### 5.2 对用户的最终回报（固定结构）

```text
结论：成功 | 部分成功 | 未执行（计划） | 被阻止 | 需要恢复 / 需要确认
依据：<关键命令 + exit_code + operation_id / state>
变更：<新增/修改/删除的文件数、目标目录、版本 from→to；无变更写“无”>
校验：<status / installation info / governance check / doctor 的结果摘要>
风险与提示：<warnings、hints、平台限制、漂移/锁/审批提醒>
下一步：<可选的具体命令或需要用户确认的问题>
```

规则：

- **未执行**必须显式写「仅生成计划，未写入」，不得把 plan 当成成功。
- 不得编造命令输出；每一步结论必须来自实际 `--output json` 的字段。
- 报错时必须回报 `code`、`exit_code`、`hints`，并对可行动项给出下一次调用（与用户确认后执行）。
- 涉及敏感信息（URL、env 变量值）遵守脱敏，不打印 token / 密码。

## 6. 核心操作（意图 → 命令）

### 6.1 只读探查（L0，无需确认）

| 意图 | 命令 |
|---|---|
| 工作区概览 | `agenthub workspace info --output json` |
| 总览 | `agenthub status --output json`（安装记录 + 操作汇总 + 治理结论） |
| 已安装 / 资产列表 | `agenthub ls --output json`；`agenthub ls --all --output json` |
| 检索资产 | `agenthub search "<query>" --output json`（过期**已信任已启用**来源会自动同步，`sync.auto=false` 可关） |
| 资产详情 | `agenthub asset info <id> --output json`；`agenthub asset validate --output json` |
| 安装记录 | `agenthub installation list --output json`；`agenthub installation info <id|asset> --output json` |
| 事务与日志 | `agenthub operation list --output json`；`agenthub operation info <op-id> --output json` |
| 平台环境 | `agenthub env list --output json`；`agenthub env inspect <agent> --output json`；`agenthub env doctor --output json` |
| 体检 / 治理 | `agenthub doctor --output json`；`agenthub governance check --output json`；`agenthub governance report --output json` |
| 工作流查询 | `agenthub workflow list --output json`；`agenthub workflow info <id> --output json` |
| 来源查询 | `agenthub asset source list --output json`；`agenthub asset source info <id> --output json` |
| 项目查询 | `agenthub project list --output json` |

### 6.2 写操作（先计划、再执行、后校验）

通用三段式：**预演 → 用户确认 → 执行 → 复核**。

1. **引入资产**（`add`）：
   - `agenthub add <asset-id|git-url> [--source] [--target <agent>] [--scope] [--project] [--version] --dry-run --output json`（总是先预演；非 TTY / JSON 下默认也只出计划）
   - 若返回 `SECURITY_BLOCKED`（来源未信任）：向用户展示来源 URL / 分支 / 待安装内容，得到明确信任授权后才可加 `--trust`；**不得用 `--yes` 代替 `--trust`**；拒绝时新注册来源会被移除。
   - 执行：`agenthub add … --yes --output json`（需要时附 `--trust`、`--confirm`）。
   - 结果形态：`planned:true`（未执行）/ 已安装含 `operation_id`、`state` / 已安装同资产走更新或 `up_to_date` / 多源歧义 `ASSET_SOURCE_AMBIGUOUS`。
2. **底层引入四步**（`add` 不适用或需显式控制时）：`asset source add` → `asset source sync <id>` → `asset source trust <id> trusted` → `asset install <id> --source <id> --target <agent> --scope … [--dry-run]`。
3. **更新**（`update`）：`agenthub update <asset-id> --dry-run --output json` → `--yes`；批量仅在用户明确要求时 `--all --yes`（逐个检查 results，部分失败要如实汇总）。用户改过的文件需要 `--confirm`（明确授权后）。
4. **卸载**（`remove`）：`agenthub remove <asset-id> --dry-run --output json` → `--yes`。若返回 `SECURITY_BLOCKED(modified_file_protection)`：说明真实语义——`--confirm` 是**保留磁盘文件并释放托管（release）**，不是删除；由用户决定后再执行。
5. **回滚**（`rollback`，无 `--dry-run`）：先 `agenthub installation info <asset> --output json` 看 `snapshots[].rollback_available` 与版本，向用户确认目标（`--to-operation <op>` 回到该操作提交后状态，或 `--to-version <v>`），再执行 `agenthub asset rollback <asset> [--to-operation <op> | --to-version <v>] [--confirm] --output json`；托管文件被改需 `--confirm`（L5）；`ROLLBACK_SNAPSHOT_UNAVAILABLE` 时列出 `available` 让用户选。
6. **恢复**（`recover`）：先 `agenthub operation recover --dry-run --output json` 展示判定；用户确认后 `agenthub operation recover --output json`；出现 `active_operation_running` 表示有活跃持锁进程，跳过并报告，不得强删锁或强杀进程。
7. **来源管理**：`asset source add/enable/disable/trust/remove`；`trust` / `enable` 属于权限类变更，需单独确认；`remove` 来源前提示将影响引用它的资产与安装。
8. **项目登记**：`agenthub project add <path> --type software --output json`（`--type` 取值 `software|documentation|knowledge|automation|research|other`，无 `--dry-run`；属本地登记，确认路径无误后执行）；`--scope project` 的安装前必须已登记。项目自身可加 `agenthub.yaml`（`kind: project`）声明所需资产，供 `governance check` 的 `project_declaration_<id>` 检查。
9. **工作流执行**（见 §6.3）。
10. **收尾复核**（每次写操作后必做）：`agenthub installation info <asset> --output json`（或 `installation list`）+ `agenthub governance check --output json`；列出未通过的检查项与 `hints`，必要时 `agenthub doctor`。

### 6.3 工作流执行（单次授权模型）

```powershell
# 1) 预演：展示命令、工作目录、digest，不创建 Operation
agenthub workflow run <id> --arg <v> --dry-run --output json
# 2) 向用户完整展示 command / work_dir / command_digest 与影响，取得针对该 digest 的明确授权
# 3) 单次授权执行（digest 必须来自上一步）
agenthub workflow run <id> --arg <v> --authorize --digest <digest> --output json
```

- 未授权调用返回 `EXECUTE_AUTH_REQUIRED`（退出码 8），属于预期拦截，不是错误。
- 授权**一次性**、绑定本次命令哈希；`--yes` 不能替代；命令或参数变化（digest 变化）后必须重新预演并重新获得授权。
- 执行前预检 executor 是否在 `PATH`；缺失返回 `ENV_UNAVAILABLE`（退出码 7），此时不产生执行记录，也不得伪造结果。
- 外部命令非零退出时 Operation 记为 `failed`，但 CLI 仍返回结果对象（`exit_code`、截断的 `stdout`/`stderr`、耗时）；如实转述并指出 `operation info <op-id>` 可回放。

### 6.4 多平台协调（Agent ↔ 资产）

- 目标平台决策顺序：用户显式 `--target` > `config.yaml` 的 `defaults.agent` > 自动探测。**不要擅自替用户改 `defaults.agent` 或平台专属配置**。
- 先 `agenthub env list --output json` 读取可用平台与 `capabilities` / `probe_only`，按能力选择落点（`file_tree` 技能目录 vs `config_merge` 合并 MCP）。
- 平台差异必须如实提示：
  - `codebuddy`：MCP 配置按「只读第一个存在的文件、不合并」的优先级取候选（用户级 `~/.codebuddy/.mcp.json` 优先、项目级 `<项目>/.mcp.json` 优先），仍支持 JSONC 注释输入但不保留注释；**项目级 MCP 首次连接需用户审批**（安装结果含 warning）。
  - `trae-cn` / `trae`：国内版技能目录 `~/.trae-cn/skills`，国际版 `~/.trae/skills`；MCP 走 `%APPDATA%/Trae CN|Trae/User/mcp.json`；**项目级 MCP 默认关闭**，需用户在设置 > MCP 手动开启，不代写客户端设置。
  - `codex`：TOML `mcp_servers`，合并保留其它 server 与自定义字段。
  - `dsh`：仅技能 `file_tree` 可用（`~/.dsh/skills`、`<项目>/.dsh/skills`，默认热监听）；MCP 需 Cordis bundle，**当前不支持**，`asset install` MCP 会返回 `ENV_UNAVAILABLE`。
- 同一平台根下多资产并存于 `<技能根>/<assetID>/`；用 `installation info` 的 `target_path` 与 `snapshots` 确认落点与回滚能力。
- `governance check` 的 `mcp_shadowed_<asset>`、`agent_env_<id>`、`file_drift`、`sidecar`、`backup_size`、`write_locks` 失败时，逐项给出原因与修复命令，不自行修改平台配置。

### 6.5 典型编排流程

| 场景 | 步骤 |
|---|---|
| 首次接入 | `workspace info` →（未初始化）`init` → `env list` → `doctor` |
| 从 Git URL 安装 | `add <url> --dry-run` → 展示来源与计划 → 授权 `--trust --yes` → 复核 `installation info` + `governance check` |
| 从索引安装 | `ls/search/asset info` 确认来源与版本 → `add <id> --source <src> --dry-run` → `--yes` → 复核 |
| 升级 | `update <id> --dry-run` → 对比 `from_version/to_version` 与变更文件 → `--yes` → 复核；漂移时 `--confirm`（先说明覆盖范围） |
| 清理 | `remove <id> --dry-run` → `--yes` → 复核；被改文件按 release 语义处理 |
| 故障处置 | `operation list` → `operation recover --dry-run` → 用户确认 → `operation recover` → `doctor` |
| 治理体检 | `governance check` → 逐项缺陷映射到命令（同步/信任/修复安装/清理备份/恢复操作） |

## 7. 权限边界（分级与授予）

| 级别 | 含义 | 例子 | 授权要求 |
|---|---|---|---|
| L0 只读 | 不改变任何状态 | `status`、`ls`、`search`、`asset info`、`installation/operation list|info`、`env list|inspect`、`governance check`、`workflow list|info`、`version` | 无需确认，可自动执行 |
| L1 计划 | `--dry-run` 只出计划 | `asset install/update`、`add/remove/update`、`workflow run --dry-run`、`operation recover --dry-run` | 无需确认，可自动执行（默认第一步） |
| L2 写入 | 新增/修改/删除本地托管状态 | `add`（无信任问题）、`update`、`remove`、`asset install|uninstall|rollback`、`recover`、`project add`、`config_merge` | 必须来自用户明确指令；执行前展示计划摘要 |
| L3 信任 | 改变来源信任级别 | `add --trust`、`asset source trust`、新来源注册 | 必须单独确认：先展示 URL / 分支 / commit / 资产条目，再授予；禁止用 `--yes` 隐式替代 |
| L4 外部执行 | 触发任意本地命令 | `workflow run --authorize --digest <sha>` | 必须展示完整 command、work_dir、digest 并获得**针对该 digest** 的明确同意；换 digest 即失效 |
| L5 破坏性覆盖/越权 | 覆盖用户改过的文件、抢占他人安装 | `--confirm`（update/uninstall/rollback）、`--force-take-ownership`、`operation recover` 无 dry-run | 默认禁止；需单独说明后果与受影响文件清单，得到明确确认；`--confirm` 卸载是保留并释放，不是删除 |

**硬性红线**：

- `--yes` 只跳过交互询问，**永不**跳过 trust 校验、漂移保护、安全策略或授权；不得把 `--yes` 当作万能开关。
- 非 TTY / `--output json` 下写命令默认**只出计划**；本技能不得在未获得确认时代为追加 `--yes`。
- 不直接编辑 `agenthub.db`、`.agenthub-installation.json`、`.agenthub-mcp-<server>.json`、Agent 平台配置文件或技能目录；一切变更只能通过 CLI 事务完成。
- 不查看、不传递、不入库任何 Git token / 密码 / 含凭据 URL（`URL_CONTAINS_CREDENTIALS` 应直接拒绝处理）。
- 不绕过锁：不删除 `<dataDir>/locks` 下的锁文件、不强杀持锁进程。

## 8. 异常处理

### 8.1 退出码 → 动作

| 退出码 | 含义 | 本技能动作 |
|---|---|---|
| 0 | 成功 | 解析 `data` 继续 / 汇报；仍要核对是否 `planned:true` |
| 1 | 通用错误 | 读 `message` 与 `details`，回报；不盲目重试相同命令 |
| 2 | 参数 / 用法错误 | 对照 `--help` 修正参数；未知 target 会列出支持列表；不猜 flag |
| 3 | 配置 / Schema / 迁移错误 | 不手改数据库或配置绕过校验；展示 `hints`，必要时建议 `workspace restore --from backups/db/agenthub-backup-<ts>.db`（先征得同意） |
| 4 | 来源同步 / 解析错误 | 检查 URL（不得含凭据）、分支、网络与 Git 凭据；可重试一次 `asset source sync <id>`，仍失败如实回报 |
| 5 | 资产冲突 / 依赖错误 | 多源：列出候选请用户选 `--source`；不可变违规（同版本内容变化）：提示升版本号后重新同步；路径被占：确认是否 `--force-take-ownership`（L5） |
| 6 | 安装 / 回滚错误 / 锁 | `TARGET_FILE_LOCKED`：从 `governance check` 的 `write_locks` 读出持锁者 pid/op，告知用户，等待或经同意最多重试 1 次；`ROLLBACK_SNAPSHOT_UNAVAILABLE`：展示 `available` 列表；`CROSS_VOLUME_UNSUPPORTED`：改目标卷或放弃 |
| 7 | 环境不可用 | `env list` / `env inspect <agent>` 确认平台；DSH 仅支持技能（MCP 明确不支持）；workflow 检查 executor 是否在 PATH；未探测到平台时让用户确认安装位置 |
| 8 | 安全策略阻止 | **绝不绕过**：按 `hints` 交给用户决定（信任来源 / `--confirm` 语义 / 启用来源）；`EXECUTE_AUTH_REQUIRED` 走 §6.3 展示 digest 重新授权 |
| 9 | 需要恢复 / 人工处理 | 只做 `operation info <op-id>` 与 `operation recover --dry-run`；出现 `RECOVERY_MANUAL_REQUIRED` 时停止并附 journal 摘要，交给用户 |

### 8.2 常见错误码速查

| 错误码 | 含义 | 下一步 |
|---|---|---|
| `SECURITY_BLOCKED` | 来源未信任 / 文件被改 / 来源停用 | 展示 `details`，请求 `asset source trust` 或 `--confirm` 授权 |
| `EXECUTE_AUTH_REQUIRED` | workflow 未授权 | 重新 dry-run 展示 digest，经确认后 `--authorize --digest` |
| `TARGET_FILE_LOCKED` | 目标/配置被别的进程持锁 | 查 `write_locks`，等待或经同意重试 |
| `ENV_UNAVAILABLE` | 平台未探测到 / DSH MCP / executor 不在 PATH | `env inspect`，检查 PATH |
| `ASSET_VERSION_IMMUTABLE_VIOLATION` | 同版本内容变 | 提示升版本号，别强改索引 |
| `ASSET_SOURCE_AMBIGUOUS` | 同 ID 多来源 | 列出候选，让用户选 `--source` |
| `ROLLBACK_SNAPSHOT_UNAVAILABLE` | 快照不可物化 | 展示 `available` 快照供选择 |
| `RECOVERY_MANUAL_REQUIRED` | 未完成操作无法自动判定 | 回报 journal，停止 |
| `CONFIG_INVALID` | 配置缺失/非法 | 检查 `workspace info` 的 `config_path/config_source`，必要时 `init` |

### 8.3 重试与停止规则

- 同一失败原因最多尝试 **3 种不同处理**（例如：修正参数、换来源/版本、等待锁释放），每次结果都记录；3 次仍失败则**停止并汇总**：现象、每条命令与退出码、`error.code`/`hints`、已尝试方案、可选路径。不要无限循环或反复执行同一失败写命令。
- 遇到退出码 8 / 9 时不做自动重试（策略/恢复判断权在用户）。
- 部分成功（如批量 `update --all` 部分失败）必须列出成功列表与失败列表及各自原因，不能报“全部成功”。
- 写入过程中被中断或报 `RECOVERY_REQUIRED`：停止后续写入，先汇报 `operation_id` 与状态，引导 `operation list/info` 与 `recover --dry-run`。

## 9. 使用限制

1. **先预演**：所有写意图默认先 `--dry-run`；用户明确说「直接执行」才可省略预演，但仍需在写前给出计划摘要（`add/update/remove` 的执行参数）。
2. **不代授信任 / 外部执行授权**：`--trust`、`--authorize --digest` 必须由用户决策；`digest` 只能来自本次 dry-run 输出。
3. **不触碰真实工作区的试验**：测试/演练一律 `agenthub --config <临时目录>\config.yaml …`，禁止拿 `~/.agenthub` 当试验田。
4. **副本与工具自身限制**：
   - `bin/agenthub.exe` 只是构建产物；若从仓库运行，升级/替换前确认没有运行中的 agenthub 占用。
   - CLI 的 `search` / `ls --all` 可能自动同步过期可信来源（产生网络访问）；离线场景下允许先关闭自动同步（`sync.auto: false`）或仅用不发请求的只读命令。
   - `asset install/update/uninstall/rollback` 属于 plumbing 命令：默认直接执行，**没有**交互确认；脚本场景下由本技能先用 `--dry-run` 控制。
5. **平台能力边界**：Trae 项目级 MCP 默认关闭（仅给 warning，不修改客户端设置）；CodeBuddy 项目级 MCP 需用户审批；DSH 的 MCP 尚未支持；不确定客户端是否需要重启/重载时，如实说明并建议用户重启客户端验证。
6. **不做**：不修改资产来源仓库里以外的外部系统状态（用户项目源码、Git 远端、平台登录态）；不发起未授权的 `workflow run`；不把 `--yes` 与 `--trust`/`--confirm`/`--authorize` 打包成“一键全做”。
7. **版本边界**：不支持的 flag、未知字段、未知 `capabilities` 一律不猜——停止并回报，请用户升级 CLI 或确认。

## 10. 复用与可扩展性

- **以意图为参数**：新增场景只需在 §6 的意图表加一行（命令 + 建议 dry-run + 权限级别），不改变 §5 输出格式与 §7 权限模型。
- **平台无关**：不要硬编码平台路径/能力；一律从 `agenthub env list --output json` 的 `capabilities`、`probe_only`、`checked_paths` 与 `installation info` 的 `placement`、`target_path` 推导。新平台（Adapter）上线后自动适配。
- **能力探测优先**：执行前用 `env inspect` / `asset info` / `workflow info` / `installation info` 确认能力与状态，再选择对应命令分支（`config_merge` vs `file_tree`）。
- **事务化组合**：多步流程每一步都是可重入的幂等命令或只读检查；写后复核固定用 `installation info` + `governance check`（必要时 `doctor`）。
- **契约稳定**：输出始终是 §5.2 的六段式 + JSON 信封摘要；扩展时只增加字段、不改已有字段语义；`schema_version` 变化时先拒绝执行并提示升级技能。
