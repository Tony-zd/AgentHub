# AgentHub 使用手册

适用版本：**0.2.0**（CLI：`agenthub`）。平台：Windows 优先（PowerShell / CMD 均可，Git Bash 亦可）。

AgentHub 是本地运行的 **AI 资产与工作流控制平面**：登记项目、接入多个 Git 资产源、索引 Skill / MCP / Workflow 等资产，并把资产**托管式**安装到 Agent 平台目录，同时记录文件所有权与操作日志。

它不是新的 AI Agent，不替代 Git、OpenSpec、UFG，也不做任务调度。

---

## 1. 边界与事实来源

| 项 | 说明 |
|---|---|
| 事实来源 | Git 资产仓库、`config.yaml`、资产 Manifest（`agenthub.yaml`） |
| SQLite | 仅作本地索引与操作状态库（`agenthub.db`），原则上可从来源与配置重建 |
| 写操作 | 安装 / 更新 / 卸载 / 回滚 / 配置合并，全部经过生命周期服务并写入 Operation 与 journal |
| 外部执行 | 只有 `workflow run` 会调用外部命令，且必须单次授权（`--authorize --digest`） |

---

## 2. 目标平台与适配状态

| `--target` | 用户级技能目录 | MCP 配置（用户级 / 项目级） | 配置形态 | 状态 |
|---|---|---|---|---|
| `workbuddy` | `~/.workbuddy/skills/<id>/SKILL.md` | `~/.workbuddy/mcp.json` / `<项目>/.workbuddy/mcp.json` | JSON `mcpServers` | 官方文档 + 本机已核实 |
| `trae-cn` | `~/.trae-cn/skills/<id>/SKILL.md` | `%APPDATA%/Trae CN/User/mcp.json` / `<项目>/.trae/mcp.json`（项目级 MCP 默认关闭，需在「设置 > MCP」开启） | JSON `mcpServers` | 官方文档 + 本机已核实（国内版） |
| `trae` | `~/.trae/skills/<id>/SKILL.md` | `%APPDATA%/Trae/User/mcp.json` / `<项目>/.trae/mcp.json` | JSON `mcpServers` | 官方文档已核实（国际版） |
| `codebuddy` | `~/.codebuddy/skills/<id>/SKILL.md` | 用户级 `~/.codebuddy/.mcp.json` 优先（次选废弃 `mcp.json`、旧版 `.codebuddy.json`）；项目级 `<项目>/.mcp.json` 优先（次选 `mcp.json`）；**只读第一个存在的文件，不合并**；支持 JSONC（注释/尾随逗号） | JSON `mcpServers` | 官方文档已核实 |
| `codex` | `~/.codex/skills/<id>` | `~/.codex/config.toml` / `<项目>/.codex/config.toml` | TOML `mcp_servers` | 兼容适配器 |
| `dsh` | `~/.dsh/skills/<id>/SKILL.md`（项目级 `<项目>/.dsh/skills`；默认热监听，无需重启） | 无文件式 MCP：由 Cordis configuration-only bundle 提供（`@deepseek-ai/dsh-mcp-client`） | — | 技能已核实可用；MCP 安装返回 `ENV_UNAVAILABLE` |

- `--target` 解析顺序：`--target` 显式指定 → `config.yaml` 的 `defaults.agent` → 自动探测第一个「已探测且非 probe-only」的平台，优先级 `workbuddy > trae-cn > trae > codebuddy > codex > dsh`。
- 项目级技能目录：`<项目>/.workbuddy/skills`、`<项目>/.trae/skills`、`<项目>/.codebuddy/skills`、`<项目>/.dsh/skills`；`--scope project` 需先用 `project add <路径>` 登记项目（`--project` 传项目路径或项目 ID，安装记录保存项目 ID）。同一平台技能根下可并存多个资产：每个资产安装到 `<技能根>/<assetID>/`，安装记录 `target_path`、边车与写锁均按资产目录隔离。
- **CodeBuddy 项目级 MCP 首次连接需要用户审批**（交互弹窗；非交互模式需 `--settings '{"enabledMcpjsonServers":["<server>"]}'`）。**Trae 项目级 MCP 默认关闭**，需用户在 Trae「设置 > MCP」打开项目级 MCP 开关后 `.trae/mcp.json` 才会生效。安装结果会附带对应 warning。
- `governance check` 的 `mcp_shadowed_<asset>` 会检查：托管条目是否写在客户端实际读取的生效文件；CodeBuddy 的 LOCAL 作用域（`~/.codebuddy.json` 的 `projects.<path>.mcpServers`）是否覆盖同名 server。
- 测试/自定义注入环境变量：`AGENTHUB_<PLATFORM>_SKILLS_OVERRIDE`、`AGENTHUB_<PLATFORM>_CONFIG_OVERRIDE`、`AGENTHUB_<PLATFORM>_HOME_OVERRIDE`（平台标识非字母数字转下划线，如 `AGENTHUB_TRAE_CN_...`；`AGENTHUB_CODEX_SKILLS_OVERRIDE` 兼容保留）。

---

## 3. 安装与构建

### 3.1 安装 CLI

构建产物 `bin/agenthub.exe` 不入库，也不要把仓库目录直接当安装目录（迁移/清理仓库后命令会失效）。构建后执行安装脚本，把 CLI 装到稳定的用户级位置：

```powershell
go build -o bin/agenthub.exe ./cmd/agenthub
powershell -ExecutionPolicy Bypass -File scripts\install-cli.ps1
```

脚本行为（幂等，不需要管理员权限）：

1. 把 `bin\agenthub.exe` 复制到 `%LOCALAPPDATA%\Programs\agenthub\agenthub.exe`（先写同目录临时文件再原子替换）；
2. 把该目录加入**用户 PATH**（已存在则跳过，不改系统 PATH）；
3. 广播 `WM_SETTINGCHANGE`，让之后从资源管理器新开的终端继承新 PATH；
4. 运行已安装的二进制验证并打印版本。

注意：

- **已经在运行的终端不会自动刷新环境变量**（Windows 不允许外部改写既有进程的环境块），安装后新开一个终端再执行 `agenthub version`；若新终端仍找不到，注销/重启一次或重启资源管理器。
- 升级时重建 `bin\agenthub.exe` 后重跑同一脚本即可替换安装副本；替换前请关闭正在运行的 `agenthub` 进程（exe 被占用会替换失败并给出提示）。
- 可选参数：`-Source <agenthub.exe 路径>`、`-InstallDir <目标目录>`。

验证：

```powershell
agenthub version
agenthub --help
```

### 3.2 从源码构建

需要 Go **≥ 1.26**（`go.mod` 的 `go` 指令为最低可构建版本）。

```bash
go build -o bin/agenthub.exe ./cmd/agenthub
go test ./...
bash scripts/check-go-mod.sh     # 版本/模块/格式/vet/双平台构建门禁
```

### 3.3 隔离一套工作区（推荐先试用）

默认配置在 `%USERPROFILE%\.agenthub\config.yaml`，数据库、缓存、备份、日志、operations 都在同一目录下。
用 `--config` 可把整套状态放到指定目录：

```powershell
agenthub --config D:\tmp\agenthub-try\config.yaml init
agenthub --config D:\tmp\agenthub-try\config.yaml env list
agenthub --config D:\tmp\agenthub-try\config.yaml asset source add s1 --url https://github.com/you/assets.git
```

`--config` 显式指定时，`agenthub.db`、`cache/`、`backups/`、`staging/`、`logs/`、`operations/`、`workspace/` 全部落在该配置目录下。

---

### 3.4 快速路径：意图命令（0.2.0 起）

日常使用推荐顶层意图命令（旧命令全部保留，脚本/CI 行为不变）：

```text
agenthub init
agenthub env list
agenthub add skill-alpha --target workbuddy --scope global      # 非交互默认只出计划；加 --yes 执行
agenthub add https://gitee.com/you/personal-ai-assets.git --trust --yes
agenthub status
agenthub update skill-alpha --yes        # 或 agenthub update --all --yes
agenthub remove skill-alpha --yes        # 修改过的文件需再加 --confirm（保留文件并释放托管）
agenthub search quality
agenthub ls --all
```

要点：

- **`add <asset-id | git-url>`**：未找到资产时自动同步已信任来源后重试；已安装同资产则走更新语义或输出 `up_to_date`。URL 形式要求仓库内只有一个资产，多资产仓库请用 `agenthub add <asset-id> --source <id>`。
- **确认三态**：TTY 交互（打印 plan → `Proceed? [y/N]`）／非 TTY 或 `--output json`（**只打印 plan，不写盘**，warning 提示加 `--yes`）／`--yes`（跳过询问直接执行，安全校验照旧）／`--dry-run`（任何环境都只出 plan）。
- **信任门禁**：`--yes` **不会**授予来源信任；新来源必须交互确认或显式 `--trust`，否则返回 `SECURITY_BLOCKED`（退出码 8），新注册但未获信任的来源会被移除（不留 pending 状态）。
- **`remove`**：非 TTY 无 `--yes` 只打印计划；交互模式遇到用户修改过的文件会询问是否“保留并释放（release）”后继续；非交互需显式 `--confirm`。
- **自动同步**：`search`、`ls --all` 会对“已启用 + 已信任”且超过 `sync.ttl_hours`（默认 24）未同步的来源自动 sync，失败只 warning、不覆盖旧索引；`config.yaml` 可设 `sync.auto: false` 关闭。
- **错误提示**：JSON 信封新增 `error.hints`，文本模式在 `error/details` 后打印 `hint:` 行（如漂移保护→`--confirm`、未信任→`asset source trust`、多来源歧义→逐候选 `--source`、Execute 授权→带 digest 的完整命令）。
- **配置发现**：配置路径解析顺序 `--config` > 环境变量 `AGENTHUB_CONFIG` > 从当前目录向上查找 `.agenthub/config.yaml`（设置 `AGENTHUB_NO_LOCAL_CONFIG=1` 可关闭）> 默认 `%USERPROFILE%\.agenthub\config.yaml`；`workspace info` 输出 `config_path` / `config_source`（`flag|env|local|default`）。
- **无参数入口**：`agenthub` 未初始化时输出 3 步引导；已初始化时等价 `agenthub status`。

---

## 4. 首次使用流程（按顺序执行）

### 步骤 1：初始化工作区

```powershell
agenthub init
# 可选：另选配置位置
agenthub --config D:\tmp\agenthub-try\config.yaml init
```

- 幂等：已存在 `config.yaml` 时保留用户改动；`--force` 才按默认值重写配置。
- 会创建目录结构并初始化 SQLite（含迁移 v1–v3）。

### 步骤 2：确认目标平台可用

```powershell
agenthub env list
agenthub env inspect workbuddy
agenthub env doctor
```

关注 `detected=true` 且 `probe_only=false`。若目标平台未安装或目录不存在，安装阶段会返回 `ENV_UNAVAILABLE`（退出码 7），**不会猜测路径**。

### 步骤 3：准备资产仓库

在 Git 仓库里每个资产一个独立目录，目录根部放 `agenthub.yaml`（`kind: asset`）。最小示例（Skill）：

```yaml
schema_version: 1
kind: asset
id: ai-coding-quality-acceptance     # 小写 kebab-case
name: AI Coding Quality Acceptance
version: 1.0.0                        # SemVer
type: skill                           # skill | mcp | rule | prompt | agent_profile | workflow | template | script
description: Multi-dimensional quality acceptance for AI-generated code.
entrypoints:
  skill: SKILL.md
```

同目录放 `SKILL.md` 等资产文件。发现规则：扫描最多 8 层，忽略 `.git`、`node_modules` 等目录；无 `kind` 的旧 Manifest 会按资产推断并发出 warning。

### 步骤 4：注册资产源

```powershell
agenthub asset source add personal-ai-assets --url https://github.com/you/personal-ai-assets.git --branch main
```

- 仅支持 `git` 源；URL 中**不得包含凭据**（`user:pass@` 会返回 `URL_CONTAINS_CREDENTIALS`，退出码 4），私有仓库请使用 Git Credential Manager。
- 本地检出目录为 `<config-dir>/cache/sources/<source-id>`。

### 步骤 5：确认来源信任

```powershell
agenthub asset source trust personal-ai-assets trusted
```

`trust` 取值：`trusted` / `untrusted` / `unknown`。新注册来源默认 `unknown`；**安装、更新、MCP 写入前要求 `trusted`**（或在配置中显式设置 `security.allow_untrusted_sources: true`），否则返回 `SECURITY_BLOCKED`（退出码 8）。

### 步骤 6：同步并建立索引

```powershell
agenthub asset source sync personal-ai-assets
# 或同步全部已启用来源
agenthub asset source sync --all
```

同步会：`git fetch` → 将本地分支硬重置到 `origin/<branch>` → 记录当前 commit → 扫描 Manifest → 重建该来源的资产索引与 workflow 登记。

注意：

- 同步失败保留旧索引与旧快照，不会破坏上一次有效索引。
- 同一 `(来源, 资产, 版本)` 绑定到不同 commit 会被不可变约束拒绝（`ASSET_VERSION_IMMUTABLE_VIOLATION`，退出码 5）；**改内容必须升版本号**。
- 索引记录的 `content_hash` 按原始字节计算，不做换行归一；同时记录当时生效的 `core.autocrlf` 到 `eol_policy`，可通过 `asset info` 查看。

### 步骤 7：查询资产

```powershell
agenthub asset list
agenthub asset search "quality acceptance"
agenthub asset info ai-coding-quality-acceptance
agenthub asset validate
```

- 同一资产 ID 出现在多个来源时不会静默选择，安装必须带 `--source`，否则报 `ASSET_SOURCE_AMBIGUOUS`（退出码 5）。
- 同一来源内同 ID 重复属于来源校验失败。

### 步骤 8：预演并安装

```powershell
agenthub asset install ai-coding-quality-acceptance --source personal-ai-assets --target workbuddy --scope global --dry-run
agenthub asset install ai-coding-quality-acceptance --source personal-ai-assets --target workbuddy --scope global
```

- `--dry-run` 只生成计划（列出每个文件的 `created` / `overwritten` 与冲突），**不写盘**。
- 不带 `--target` 时按第 2 节顺序自动探测平台；未知平台返回退出码 2。
- 目标路径规则：`<平台技能根>/<asset-id>/<资产内相对路径>`（global）；项目级为 `<project>/.<platform>/skills/<asset-id>/...`（`--scope project --project <path>`）。
- 同路径被其它安装占用时返回 `TARGET_PATH_OWNED_BY_OTHER_INSTALLATION`（退出码 5）；确认接管可加 `--force-take-ownership`。
- 当前 `asset install` **没有交互式确认**：直接执行，写操作记录为 Operation；`--yes` 只被接受，不会跳过任何安全校验。建议先 `--dry-run`。

### 步骤 9：查看安装记录与自检

```powershell
agenthub installation list
agenthub installation info ai-coding-quality-acceptance
agenthub governance check
agenthub doctor
```

---

## 5. 命令参考

### 5.1 全局参数

```text
--config <path>       指定 config.yaml（同时隔离整套状态目录）
--workspace <path>     覆盖 workspace root
--output text|json     输出格式（JSON 为统一信封 schema_version/ok/command/data/warnings/error）
--no-color             禁用颜色
--verbose              诊断输出到 stderr
--yes                  跳过交互确认（不跳过安全校验）
```

### 5.2 工作区

| 命令 | 说明 |
|---|---|
| `agenthub init [--force]` | 初始化配置、目录与数据库（幂等） |
| `agenthub version` | 版本信息 |
| `agenthub workspace info` | 工作区信息 |
| `agenthub workspace validate` | 校验配置与目录 |
| `agenthub workspace restore --from <backup.db>` | 从备份恢复数据库：先只读校验备份（SQLite + `schema_migrations` 且版本不超前）→ 当前库另存 `<db>.pre-restore-<ts>` → 原子替换 → 重开迁移验证 |
| `agenthub doctor` | 配置、目录、数据库、来源、治理检查汇总 |

### 5.3 项目

| 命令 | 说明 |
|---|---|
| `agenthub project add <path> [--name --type --description --tags]` | 注册项目；`--type`：`software` / `documentation` / `knowledge` / `automation` / `research` / `other`（默认 `other`） |
| `agenthub project list` / `info <id>` | 列表 / 详情 |
| `agenthub project update <id> [--name --type --description]` | 修改元数据 |
| `agenthub project relocate <id> --path <new-path>` | 项目路径移动后重定位 |
| `agenthub project remove <id>` | 只删除索引，不删除项目目录 |
| `agenthub project doctor <id>` | 检查项目声明与安装一致性 |

项目根目录可放 `kind: project` 的 `agenthub.yaml` 声明资产依赖；本地覆盖文件（`.agenthub/`）只能增删 `assets` 列表或收紧版本约束，不能改 `id` / `type`。

### 5.4 资产来源

| 命令 | 说明 |
|---|---|
| `agenthub asset source add <id> --url <url> [--branch main] [--name --priority --type git]` | 注册 Git 源（拒绝含凭据 URL） |
| `agenthub asset source list` / `info <id>` | 列表 / 详情 |
| `agenthub asset source sync [id] [--all]` | 同步并重建索引 |
| `agenthub asset sync` | 等价于 `asset source sync --all`（同步全部已启用来源） |
| `agenthub asset source trust <id> <trusted\|untrusted\|unknown>` | 设置信任级别 |
| `agenthub asset source enable\|disable <id>` | 启用 / 停用（停用后同步被拒绝） |
| `agenthub asset source remove <id>` | 移除来源记录 |

### 5.5 资产与安装

| 命令 | 说明 |
|---|---|
| `agenthub add <asset-id \| git-url> [--source] [--target] [--scope] [--project] [--version] [--trust] [--confirm] [--dry-run] [--yes]` | 意图命令：一步完成解析/注册/同步/信任/安装（见 §3.4） |
| `agenthub remove <asset-id> [--confirm] [--dry-run] [--yes]` | 意图命令：卸载（默认只出计划；确认语义见 §3.4） |
| `agenthub update [asset-id] [--all] [--dry-run] [--confirm] [--yes]` | 意图命令：更新单个或全部已安装资产 |
| `agenthub status` / `ls [--all]` / `search [query]` | 状态总览 / 已安装列表 / 资产检索（自动同步过期可信来源） |
| `agenthub asset list` / `search [query]` / `info <id>` / `validate` | 索引查询与 Manifest 校验 |
| `agenthub asset install <id> [--source] [--target] [--scope global\|project] [--project <path>] [--version] [--dry-run] [--force-take-ownership] [--target-path <dir>] [--config-path <file>]` | 托管安装（`--target-path` / `--config-path` 为显式覆盖，主要用于测试或自定义位置） |
| `agenthub asset update <id> [--source] [--version] [--dry-run] [--confirm]` | 更新到指定版本（默认最新）；用户改过文件需 `--confirm` |
| `agenthub asset uninstall <id> [--confirm]` | 卸载；用户改过的托管文件默认拒绝（退出码 8，且不产生残留 Operation），`--confirm` 才继续（**保留文件并释放托管，不是删除**） |
| `agenthub asset rollback <id> [--to-operation <op>] [--to-version <v>] [--confirm]` | 回滚到指定历史快照（不可变快照清单寻址）；当前托管文件被修改时需 `--confirm` |
| `agenthub installation list` / `info <id>` | 查看安装记录（`info` 接受 installation id 或 asset id） |
| `agenthub operation list` / `info <id>` | 操作列表与 journal 重放（step → before/after） |
| `agenthub operation recover [--dry-run]` | 恢复未完成操作（判定表见第 8 节） |

### 5.6 环境、治理、工作流

| 命令 | 说明 |
|---|---|
| `agenthub env list` / `inspect <agent>` / `doctor` | 平台探测（目录、版本、能力、`probe_only`、`checked_paths`），结果 upsert 到 `environments` 表快照 |
| `agenthub governance check` / `report` | 治理检查（配置、来源、Agent 环境、冲突、项目声明、未完成操作、漂移、边车、备份占用） |
| `agenthub workflow list` / `info <id>` | 已登记工作流（来自 `type: workflow` 资产） |
| `agenthub workflow run <id> [--arg ...] [--dry-run] [--authorize --digest <sha>]` | 单次授权后执行外部命令，见第 9 节 |

---

## 6. 资产 Manifest 与特殊类型

### 6.1 字段

| 字段 | 必需 | 说明 |
|---|---|---|
| `schema_version` | 是 | 当前仅支持 `1` |
| `kind` | 是（新资产） | `asset`；`kind: project` 表示项目声明文件 |
| `id` | 是 | 小写 kebab-case，3–64 字符 |
| `name` / `version` / `type` / `description` | 是 | `version` 必须 SemVer；未知 `type` 会索引为 `unknown` 而不阻断整仓 |
| `entrypoints` | 否 | 入口文件映射；入口文件必须存在且位于资产目录内 |
| `dependencies` | 否 | 直接依赖（`id` / `source` / `version` / `optional`） |
| `compatibility` / `tags` / `license` / `authors` / `homepage` / `security` / `install` | 否 | 元数据，未知字段只 warning |
| `executor` / `requirements` | 仅 workflow | 外部执行器命令名；`entrypoints.workflow` 为传入该命令的入口 |
| `mcp` | 仅 `type: mcp` | `{server, command, args, env}`，`server` 需匹配 `^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$` |

### 6.2 MCP 资产示例

```yaml
schema_version: 1
kind: asset
id: mcp-filesystem
name: Filesystem MCP
version: 1.0.0
type: mcp
description: Filesystem MCP server definition.
mcp:
  server: filesystem
  command: npx
  args: ["-y", "@modelcontextprotocol/server-filesystem", "D:/Projects"]
  env:
    TOKEN: "${GITHUB_TOKEN}"   # 保持原文写入配置，不展开、不进日志
```

### 6.3 Workflow 资产示例

```yaml
schema_version: 1
kind: asset
id: wf-openspec-refine
name: OpenSpec Refine
version: 1.0.0
type: workflow
description: Run an external spec refinement command.
executor: openspec
entrypoints:
  workflow: run
requirements:
  - openspec
```

---

## 7. 安装语义、数据落点与恢复

### 7.1 两种 placement

| placement | 适用资产 | 行为 |
|---|---|---|
| `file_tree` | 除 mcp 外资产 | 把资产目录内普通文件（忽略 `.git`、`node_modules`、符号链接）复制到目标 `<技能根>/<asset-id>/...` |
| `config_merge` | `type: mcp` | 不复制文件；把 `mcp` 段合并写入 Agent 配置文件（TOML `mcp_servers` 或 JSON `mcpServers`） |

### 7.2 安装事务（10 阶段）

`Resolve → Validate/Plan → 记录 Operation(planned) → Backup → Stage（同卷临时文件） → Verify → Apply（rename 替换） → Post-Validate（读回哈希） → Commit（installation / installation_files / 边车） → Cleanup`

- **journal 先行**：`operations/<op-id>.jsonl` 每条记录先 `fsync`，再执行副作用；apply 的幂等键 = `opID + 规范化目标路径 + 期望前置哈希`。
- **同卷 staging**：临时文件写在目标父目录（`.agenthub.tmp.<opID>.<序号>`），再 `rename` 替换；跨卷会返回 `CROSS_VOLUME_UNSUPPORTED`。
- **Commit 失败**：Operation 置 `recovery_required`，保留 journal 与备份，不执行 Cleanup。
- **边车文件**：安装成功后写只读 `.agenthub-installation.json` 到目标根目录，并在 `backups/installations/<installation-id>.json` 留镜像。

### 7.3 数据落点（默认 `<config-dir>` = `%USERPROFILE%\.agenthub`）

```text
config.yaml
agenthub.db
cache/sources/<source-id>/         # git 检出
operations/<op-id>.jsonl           # 前瞻日志
backups/<op-id>/                   # 被覆盖文件 / 更新前快照
backups/installations/<inst-id>.json
backups/agenthub-backup-<ts>.db    # 迁移/恢复备份
staging/  logs/  workspace/
```

MCP 配置合并的备份统一落在工作区 `<backups>/config/<opID>.toml|.json`（不再在用户配置目录或项目目录旁写 `.agenthub-backups/`）；旧位置的存量备份在回滚/卸载时仍兼容读取。

### 7.4 卸载 / 更新 / 回滚

- **卸载**：只删除该安装记录中、且哈希仍等于 `installed_sha256` 的文件；用户修改过的文件会拒绝并返回 `SECURITY_BLOCKED`（退出码 8，且不会留下未完成 Operation）。`--confirm` 才继续，但注意：**`--confirm` 不会删除被修改的文件，而是将其“释放（release）”——保留磁盘文件、解除托管并清除其在 AgentHub 的安装记录**。`write_mode=overwritten` 的 MCP 条目在卸载时还原用户原条目（备份可用时）。卸载后属于本安装的边车 `.agenthub-installation.json` 会被清理，清空后的资产目录也会一并移除。
- **更新**：先做漂移检查，输出 `changed / added / removed` 差异；同版本同修订直接 `up_to_date`；新文件若命中其它安装占用仍按冲突拒绝；失败会还原旧文件并回退 Installation 状态。
- **回滚（file_tree）**：每次成功 install / update / rollback 提交后写入不可变快照清单 `<backups>/snapshots/<op-id>.json`（版本、revision、完整文件清单）。回滚寻址：`--to-operation <op>` 回到该操作提交完成后的目标状态；`--to-version <v>` 回到曾安装过的指定版本；留空回到当前状态之前的上一个成功快照。执行时按目标 Git commit 物化完整文件集（恢复被删文件、移除新增文件），复用更新引擎（备份/同卷 staging/写后校验/更新既有 Installation 并保持 `installed`/重写边车与快照）。回滚前做漂移检查：当前托管文件被修改时必须加 `--confirm`，否则 `SECURITY_BLOCKED`（退出码 8）。目标快照不可物化时返回 `ROLLBACK_SNAPSHOT_UNAVAILABLE`（退出码 6）并列出可用快照。`installation info` 的 `snapshots` 字段标注每个快照是否可回滚。
- **回滚（config_merge）**：`--to-operation <op>` 读取该次写入前的配置备份（`<backups>/config/<op>.<ext>`）恢复托管键；`--to-version <v>` 查找 `from_version=v` 的最近一次更新并用其备份；留空回到最近一次更新的上一版。只替换 `<section>.<server>` 的 `command` / `args` / `env`，其它 server 与自定义字段保留。条目仍在时 Installation 保持 `installed` 并把版本/托管哈希回退到目标版本（回滚后仍可 update / uninstall）；仅当条目被整体移除时才置 `rolled_back`。

### 7.5 未完成操作恢复（`operation recover`）

| journal 最后状态 | 动作 |
|---|---|
| `planned` / `backed_up` / `staged` | 标记 `failed`，清理临时文件（目标尚未被替换） |
| `applied` / `rolling_back` | 已存在安装记录 → `complete_commit`；目标文件与计划一致 → 完成提交；否则 → 从备份回滚；都不行 → `recovery_required`（需人工） |
| `committed` 但边车缺失 | 补写边车 |
| `recovery_required` | 仅报告（需人工处理） |

`--dry-run` 只报告不改状态；存在需人工项且非 dry-run 时返回 `RECOVERY_MANUAL_REQUIRED`（退出码 9）。

---

## 8. MCP 配置合并规则

- 目标文件与形态由 Adapter 声明（WorkBuddy / Trae / CodeBuddy：JSON + `mcpServers`；Codex：TOML + `mcp_servers`）。
- 只写 `<section>.<server>` 的托管键 `command` / `args` / `env`；**其它 server、顶层字段、条目内自定义字段原样保留**（如 Trae 的 `fromGalleryId`）。
- `env` 中的 `${VAR}` 保持原文写入，不展开、不进入日志。
- 写入前备份到 `<backups>/config/<opID>.<ext>`；同卷临时文件 + rename 原子写（`os.CreateTemp` 随机名，防并发撞名）；目标配置文件全程持有跨进程写锁。
- 写入后的漂移基线 = 托管键规范化 JSON 的 sha256；用户修改过条目后更新/卸载需 `--confirm`（退出码 8）。
- 卸载时：`write_mode=created` 删除托管键，条目无其它键则移除整个 server；`write_mode=overwritten` 且备份可用则还原用户原定义。
- 写配置记录为 `operation_type=config_write` 的 Operation。
- **JSONC 兼容**：JSON 平台（CodeBuddy 等）解析时支持 `//`、`/* */` 注释、尾随逗号与 UTF-8 BOM（词法状态机剥离，字符串内 `https://` 不受影响）；写回为规范 JSON（注释不保留，原文见写入前备份）。TOML（Codex）注释同样在写回后不保留。
- **边车**：`config_merge` 的边车按 server 唯一命名为配置目录下 `.agenthub-mcp-<server>.json`（避免同一配置文件的多个 server 互相覆盖）；file_tree 仍为 `.agenthub-installation.json`。

---

## 9. workflow run 的授权模型

```powershell
agenthub workflow run wf-openspec-refine --dry-run --arg refine
# 输出包含 command / work_dir / command_digest
agenthub workflow run wf-openspec-refine --arg refine --authorize --digest <上一步的 digest>
```

- 未授权调用：打印命令、工作目录与 `command_digest`，返回 `EXECUTE_AUTH_REQUIRED`（退出码 8），不创建 Operation、不执行。
- 授权是**单次**的，绑定本次命令哈希；`--yes` 不能替代，也不写入配置。
- 无论成功失败都会记录一条 `workflow_run` Operation、journal 与审计事件；外部命令非零退出时 Operation 记为 `failed`，CLI 仍返回结果对象（含 `exit_code`、`stdout`/`stderr` 截断、耗时）。
- 命令构造：`<executor> [entrypoint] [--arg ...]`，工作目录 = 工作流资产目录。
- **执行前预检**：授权通过后、创建 Operation 前检查 executor 是否在 `PATH` 上；找不到返回 `ENV_UNAVAILABLE`（退出码 7），不产生执行记录。

---

## 10. 自检与治理

```powershell
agenthub doctor
agenthub governance check --output json
```

`governance check` 当前包含：配置 schema 校验、来源同步状态、来源本地目录存在性、来源 trust、活跃安装目标平台的 Agent 环境可用性（`agent_env_<id>`，需 `detected` 且非 probe-only）、跨源同 ID 冲突（`identity_conflict`）、项目声明资产是否已安装、未完成 Operation、托管文件哈希漂移、边车文件、备份目录与占用（对比 `backup_max_bytes`，默认 2 GiB）、资产索引数量。

`env list` / `inspect` / `doctor` 会把探测结果 upsert 到 `environments` 表（`detected`、`version`、`snapshot`、`checked_at`）。

`doctor` 在治理检查之外还检查配置目录、数据库等基础项。**注意**：来源未设为 `trusted` 时 `doctor` 会报失败（这是策略提示，不是程序错误）。

---

## 11. 退出码与常见错误

| 退出码 | 含义 |
|---|---|
| 0 | 成功 |
| 1 | 通用错误 |
| 2 | 参数 / 用法错误（未知命令、未知 target、非法参数） |
| 3 | 配置 / Schema / 数据库迁移错误 |
| 4 | 来源同步或解析错误（含 `URL_CONTAINS_CREDENTIALS`） |
| 5 | 资产冲突或依赖错误（含 `ASSET_VERSION_IMMUTABLE_VIOLATION`、`TARGET_PATH_OWNED_BY_OTHER_INSTALLATION`） |
| 6 | 安装 / 回滚错误（含 `CROSS_VOLUME_UNSUPPORTED`、`TARGET_FILE_LOCKED`） |
| 7 | 环境不满足（`ENV_UNAVAILABLE`：平台未探测到；DSH 的 MCP 尚不支持；workflow executor 不在 PATH） |
| 8 | 安全策略阻止（`SECURITY_BLOCKED`、`EXECUTE_AUTH_REQUIRED`、`PATH_ESCAPE_DETECTED`） |
| 9 | 需要恢复 / 人工处理（`RECOVERY_REQUIRED`、`RECOVERY_MANUAL_REQUIRED`） |

常用错误处理：

| 错误码 | 常见原因 | 处理 |
|---|---|---|
| `ENV_UNAVAILABLE` | 目标平台未探测到；对 DSH 安装 MCP（走 Cordis bundle，尚未实现）；或 workflow executor 不在 PATH | `env list` / `env inspect <agent>` 确认目录与配置；DSH 仅支持技能安装；workflow 检查 executor 是否在 PATH |
| `TARGET_FILE_LOCKED` | 另一进程正持有同一目标/同一配置文件的写锁（或文件被外部程序占用） | 查看 `governance check` 的 `write_locks` 获知持锁 pid/op；等待其结束或调大 `security.lock_timeout_ms`（默认 5000ms） |
| `SECURITY_BLOCKED` | 来源未 trusted；用户修改过托管文件；来源被停用 | `asset source trust <id> trusted`；或 `--confirm`；或启用来源 |
| `TARGET_PATH_OWNED_BY_OTHER_INSTALLATION` | 目标路径已被其它安装占用 | 先卸载占用方，或确认后 `--force-take-ownership` |
| `ASSET_VERSION_IMMUTABLE_VIOLATION` | 同版本号内容变化（commit 变了） | 提升 Manifest 版本号后重新提交、同步 |
| `ASSET_SOURCE_AMBIGUOUS` | 同 ID 资产存在于多个来源 | 安装时显式 `--source <id>` |
| `SOURCE_SYNC_FAILED` | 网络 / 凭据 / 分支名错误 | 在缓存目录手动执行 `git fetch` 检查；确认 URL 不含凭据、Git 凭据管理器可用 |
| `RECOVERY_MANUAL_REQUIRED` | 未完成操作无法自动判定 | 看 `operation info <id>` 的 journal，再人工处理；`operation recover --dry-run` 先预演 |
| `DB_MIGRATION_FAILED` | 数据库损坏或迁移失败 | 用 `workspace restore --from backups/db/agenthub-backup-<ts>.db` 恢复 |

所有命令加 `--output json` 返回统一信封；错误时 `error.code` / `error.exit_code` / `error.details` 可用于脚本判断，`error.hints`（可能缺省）给出下一步建议；文本模式以 `hint:` 行输出同样内容。

---

## 12. 注意事项与已知限制

1. **先 dry-run 再写盘**：`asset install` / `asset update` 当前没有交互确认，`--dry-run` 是唯一预演手段；`--yes` 不跳过任何安全校验。
2. **信任是写操作前置**：新来源默认 `unknown`，安装 / 更新 / 配置写入会被阻止；同步本身允许但会带 warning。
3. **版本不可变**：同版本改内容必须升版本号，否则同步直接失败（退出码 5）。
4. **路径与换行**：Windows 上路径按大小写不敏感比较，词法非法（尾点/空格/保留设备名）在计划阶段拒绝；`content_hash` 依赖 checkout 换行策略，跨机器复现请在仓库加 `.gitattributes` 固定 EOL，并用 `asset info` 查 `eol_policy`。
5. **回滚说明**：file_tree 回滚按快照清单的 Git revision 从来源仓库物化文件；若来源仓库被 force-push 且本地对象已被 GC 回收，该快照不可回滚，会返回 `ROLLBACK_SNAPSHOT_UNAVAILABLE` 并列出可用快照。`config_merge` 回滚依赖写入前配置备份；若首次安装时配置文件不存在，回滚到该次安装会移除托管 server 条目。
6. **DSH**：技能支持文件式接入（`~/.dsh/skills`、`<项目>/.dsh/skills`，默认热监听）；MCP 走 Cordis configuration-only bundle，当前对 DSH 安装 MCP 会返回 `ENV_UNAVAILABLE`（后续实现 bundle placement）。
7. **项目级实机验证**：各平台的全局/项目级路径已按官方文档与 regedit/本机目录核实；客户端是否需要重启/重载才识别新技能，以及 Trae「项目级 MCP」开关的确切设置键名，仍属人工核验项（安装结果已对 Trae 项目级 MCP 与 CodeBuddy 项目级审批给出 warning）。
8. **并发**：install / update / uninstall / rollback / config_merge / recover / source sync 已加跨进程 OS 句柄锁（Windows `LockFileEx` / Unix `flock`，进程被强杀由内核释放）。冲突返回 `TARGET_FILE_LOCKED`（退出码 6）并带持锁者 pid/op_id；`governance check` 的 `write_locks` 报告活跃持锁者；不做自动抢占。
9. **备份保留范围**：`backups/ops/<opID>/` 与 `backups/config/<opID>.<ext>` 合计按 `backup_max_count`（默认 10）与 `backup_max_bytes`（默认 2 GiB）清理；`backups/db/agenthub-backup-*.db` 按 `backup_db_keep`（默认 5）、`backups/db/pre-restore-*.db` 按 `backup_pre_restore_keep`（默认 3）清理；`security.backup_protect_globs` 命中的项永不清理；每次删除写入 `audit_events(backup_pruned)`。旧 `.agenthub-backups/` 不再新增写入。
10. **Workflow 执行器**：执行前已预检 executor 是否存在（缺失退出码 7）；仍不实现工作流编排，只记录调用结果。
11. **MCP 配置文件**：TOML 与 JSON 注释在写回后不保留（JSONC 可解析，原文见写入前备份）；JSON 会按 2 空格缩进重排。
12. **依赖**：目前只做直接依赖记录与索引，没有完整传递闭包求解；复杂依赖需要人工确认。

---

## 13. 快速复盘（一屏版）

```powershell
# 1) 初始化与平台确认
agenthub init
agenthub env list

# 2) 接入资产源并索引
agenthub asset source add personal-ai-assets --url https://github.com/you/personal-ai-assets.git --branch main
agenthub asset source trust personal-ai-assets trusted
agenthub asset source sync --all
agenthub asset search "quality acceptance"

# 3) 预演并安装到 WorkBuddy（或 --target trae / codebuddy / codex；留空自动探测）
agenthub asset install ai-coding-quality-acceptance --source personal-ai-assets --target workbuddy --scope global --dry-run
agenthub asset install ai-coding-quality-acceptance --source personal-ai-assets --target workbuddy --scope global

# 4) 验证
agenthub installation list
agenthub governance check

# 5) 日常：更新 / 卸载 / 恢复
agenthub asset update ai-coding-quality-acceptance --dry-run
agenthub asset uninstall ai-coding-quality-acceptance
agenthub operation list
agenthub operation recover --dry-run
```
