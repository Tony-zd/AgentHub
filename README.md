# AgentHub — Personal AI Workspace Manager

AgentHub 是运行于个人 Windows 设备上的 **AI 资产与工作流管理器**（CLI 优先）。
它统一登记个人项目、连接多个 Git 资产来源、索引跨项目可复用资产（Skill / Rule / Prompt / MCP / Workflow 等），
并通过适配器把资产**托管式**安装到指定 Agent 环境（WorkBuddy / Trae 国内版 / Trae 国际版 / CodeBuddy 优先，Codex 兼容，DSH 支持技能文件式接入）。

> AgentHub 是管理控制平面，不是新的 AI Agent；不替代 Git、OpenSpec、Spec Kit、UFG 或具体 Agent 产品。

完整使用手册（步骤、注意点与限制）：[docs/manual.md](docs/manual.md)。

## 快速开始

Windows 安装 CLI（构建产物不入库，装到稳定的用户级目录，无需管理员）：

```powershell
go build -o bin/agenthub.exe ./cmd/agenthub
powershell -ExecutionPolicy Bypass -File scripts\install-cli.ps1   # 复制到 %LOCALAPPDATA%\Programs\agenthub、加入用户 PATH、广播环境变更并自检
# 新开一个终端后：
agenthub version
```

高层意图命令（0.2.0 起，推荐日常使用；旧命令全部保留给脚本与 CI）：

```text
agenthub init                       # 初始化工作区（也可省略 --config，自动向上查找 .agenthub/config.yaml）
agenthub env list                   # 查看探测到的 Agent 平台
agenthub add skill-alpha --target workbuddy --scope global   # 注册/信任/同步/安装一步到位（非交互默认只出计划，加 --yes 执行；信任需 --trust 或交互确认）
agenthub status                     # 安装记录 + 操作汇总 + 治理结论
agenthub update skill-alpha --yes   # 更新（--all 批量）
agenthub remove skill-alpha --yes   # 卸载（修改过的文件默认拒绝，--confirm 为保留文件并释放托管）
agenthub search alpha / ls --all    # 检索（过期可信来源自动同步，sync.auto=false 可关闭）
```

底层 plumbing 命令：

```text
agenthub init
agenthub project add D:\Projects\ReadKeep --type software
agenthub asset source add personal-ai-assets --url https://github.com/you/personal-ai-assets.git --branch main
agenthub asset source trust personal-ai-assets trusted
agenthub asset source sync --all
agenthub asset search "quality acceptance"
agenthub asset install ai-coding-quality-acceptance --source personal-ai-assets --target codex --scope global --dry-run
agenthub asset install ai-coding-quality-acceptance --source personal-ai-assets --target codex --scope global
agenthub installation list
agenthub doctor
```

所有命令支持 `--output json`（统一 envelope：`schema_version / ok / command / data / warnings / error`）。
`--config <path>` 可隔离整套工作区（数据库、缓存、备份、日志、operations 均落在该配置目录下），便于测试与多实例。

## 已实现能力（V0.1–V0.3 骨架）

| 领域 | 命令 | 状态 |
|---|---|---|
| 工作区 | `init` `version` `workspace info\|validate\|restore` `doctor` | 已实现 |
| 项目登记 | `project add\|list\|info\|update\|relocate\|remove\|doctor` | 已实现 |
| 资产来源 | `asset source add\|list\|info\|sync\|enable\|disable\|remove\|trust` | 已实现 |
| 资产索引 | `asset list\|search\|info\|validate`（Manifest 校验、content_hash v1、跨源冲突标记） | 已实现 |
| 安装生命周期 | `asset install\|update\|uninstall\|rollback`（dry-run / 事务 / 备份 / 边车文件；MCP 走 `placement=config_merge` 配置合并） | 已实现 |
| 安装查询 | `installation list\|info`、`operation list\|info\|recover` | 已实现 |
| 环境 | `env list\|inspect\|doctor`（多平台 Adapter：WorkBuddy / Trae 国内版 / Trae 国际版 / CodeBuddy / Codex 兼容 / DSH 技能） | 已实现 |
| Workflow | `workflow list\|info\|run`（登记、外部调用、单次 Execute 授权） | 已实现 |
| 治理 | `governance check\|report` | 已实现 |
| 意图命令（0.2.0） | `add` `ls` `search` `update` `remove` `status`、无参数引导视图、错误 `hints`、就近配置发现、自动同步（`sync.auto`/`ttl_hours`） | 已实现 |
| 待补 | `workflow` 的更多 executor；DSH MCP 的 Cordis bundle placement；MCP 配置注释保留（AST 局部写） | 待实现 |

## 支持的 Agent 平台（Adapter）

目标环境以国内平台为主，Codex 为兼容适配器；DSH 支持技能文件式接入（MCP 需 Cordis bundle，尚未实现）：

| 平台（`--target`） | 用户级技能目录 | MCP 配置（用户级 / 项目级） | 配置形态 | 状态 |
|---|---|---|---|---|
| `workbuddy` | `~/.workbuddy/skills/<id>/SKILL.md` | `~/.workbuddy/mcp.json` / `<项目>/.workbuddy/mcp.json` | JSON `mcpServers` | 官方文档 + 本机已核实 |
| `trae-cn` | `~/.trae-cn/skills/<id>/SKILL.md` | `%APPDATA%/Trae CN/User/mcp.json` / `<项目>/.trae/mcp.json`（项目级 MCP 默认关闭，需手动开启） | JSON `mcpServers` | 官方文档 + 本机已核实（国内版） |
| `trae` | `~/.trae/skills/<id>/SKILL.md` | `%APPDATA%/Trae/User/mcp.json` / `<项目>/.trae/mcp.json` | JSON `mcpServers` | 官方文档已核实（国际版） |
| `codebuddy` | `~/.codebuddy/skills/<id>/SKILL.md` | 用户级 `~/.codebuddy/.mcp.json` 优先（次选已废弃 `mcp.json`、旧版 `.codebuddy.json`）；项目级 `<项目>/.mcp.json` 优先（次选 `mcp.json`）；**只读第一个存在的文件，不合并**；支持 JSONC 注释/尾随逗号 | JSON `mcpServers` | 官方文档已核实 |
| `codex` | `~/.codex/skills/<id>` | `~/.codex/config.toml` / `<项目>/.codex/config.toml` | TOML `mcp_servers` | 兼容适配器 |
| `dsh` | `~/.dsh/skills/<id>/SKILL.md`（及共享 `~/.agents/skills`，默认热监听） | 无文件式 MCP：走 Cordis configuration-only bundle（`@deepseek-ai/dsh-mcp-client` + `plugin_manager`） | — | 技能本机源码已核实；MCP 暂拒绝（`ENV_UNAVAILABLE`） |

- 解析顺序：`--target` 显式 → `defaults.agent` 配置 → 按 `workbuddy > trae-cn > trae > codebuddy > codex > dsh` 自动探测；探测不到返回 `ENV_UNAVAILABLE`（退出码 7），不猜路径。
- 路径与配置形态集中在 `internal/adapters/agent/specs.go`。项目级技能目录：`<项目>/.workbuddy/skills`、`<项目>/.trae/skills`、`<项目>/.codebuddy/skills`、`<项目>/.dsh/skills`。
- CodeBuddy 项目级 MCP 首次连接需用户审批；Trae 项目级 MCP 需在「设置 > MCP」手动开启；`governance check` 的 `mcp_shadowed_<asset>` 会检查托管条目是否写入客户端实际读取的生效文件。
- 测试注入：`AGENTHUB_<PLATFORM>_SKILLS_OVERRIDE` / `_CONFIG_OVERRIDE` / `_HOME_OVERRIDE`（平台标识非字母数字转下划线，如 `AGENTHUB_TRAE_CN_...`；`AGENTHUB_CODEX_SKILLS_OVERRIDE` 保持兼容）。

## 设计契约（已冻结）

实现与设计文档一一对应（设计包位于 `docs/design` 对应的 v0.2.0 设计包）：

- **枚举字典与状态机**：`internal/domain/enums.go`（02 §4，含 Operation / Installation / 所有权迁移邻接表）
- **错误码 → 退出码**：`internal/errors/codes.go`（08 §8/§8.1，32 个错误码 + 4 个警告码，单点映射 ADR-011）
- **路径规范化**：`internal/infrastructure/pathnorm`（04 §7，唯一实现 `Canonical`，含词法边界与大小写比较）
- **URL 凭据红线**：`internal/infrastructure/urlscrub`（05 §8，入口拒绝 + 全通道脱敏 + 审计哈希）
- **SQLite schema**：`internal/infrastructure/database/migrations.go`（09 §3，含部分唯一索引与不可变版本索引）
- **Manifest 契约**：`internal/domain/manifest`（03，`kind: asset`、发现规则、`content_hash` v1）
- **前瞻日志**：`internal/infrastructure/journal`（06 §5.1，每步 Append+fsync，幂等键可重放）
- **同卷提交协议**：`internal/application/install`（06 §5.2，staging 在目标父目录、跨卷拒绝）
- **多平台 Adapter**：`internal/adapters/agent`（07 §3，注册表 + 平台 Spec；WorkBuddy / Trae 国内版 / Trae 国际版 / CodeBuddy 一等、Codex 兼容、DSH 技能接入）
- **跨进程写锁**：`internal/infrastructure/lockfile`（06 §10，Windows `LockFileEx` / Unix `flock`，进程退出由内核释放）

## 仓库结构

```text
cmd/agenthub/                 CLI 入口（错误→退出码单点收口）
internal/
  cli/                        Cobra 命令树、JSON envelope、集成测试
  config/                     config.yaml 加载/默认值/校验
  domain/                     枚举字典、Manifest 解析与哈希
  errors/                     错误码表与退出码映射
  application/                project / source / asset / install / governance 服务
  adapters/agent/             多平台 Adapter 注册表 + 平台 Spec（workbuddy/trae-cn/trae/codebuddy/codex/dsh）
  infrastructure/             database / journal / lockfile / pathnorm / urlscrub
scripts/check-go-mod.sh       Go 版本与模块门禁（本地与 CI 共用）
scripts/install-cli.ps1       Windows 用户级安装脚本（复制到 LOCALAPPDATA、写用户 PATH、广播环境变更、自检）
scripts/clean-windows-path.ps1 PATH 清理脚本（去空项/语义重复项/指定陈旧目录；默认预览，-Apply 才写并备份）
.github/workflows/ci.yml      CI：ubuntu 门禁 + ubuntu/windows 双平台测试
```

## 开发与测试

```bash
bash scripts/check-go-mod.sh   # 版本与模块门禁：go 指令 / 工具链下限 / go mod verify / tidy / gofmt / vet / 双平台构建
go test ./...                  # 单元测试 + CLI 集成测试（含本地 bare git 仓库，不依赖外网）
go build -o bin/agenthub.exe ./cmd/agenthub
```

### 持续集成（`.github/workflows/ci.yml`）

| 作业 | 运行环境 | 内容 |
|---|---|---|
| `go version & module gate` | ubuntu-latest | 按 `go.mod` 的 `go` 指令装配工具链（`GOTOOLCHAIN=local`，禁止静默升级）；`scripts/check-go-mod.sh`：go 指令格式、工具链 ≥ 声明版本、禁止本地路径 `replace`、`go mod verify`、`go mod tidy -diff`、gofmt、`go vet`、本机与 `linux/amd64` 构建（`CGO_ENABLED=0`） |
| `tests (ubuntu / windows)` | ubuntu-latest（`core.autocrlf=false`）与 windows-latest（`core.autocrlf=true`）矩阵 | 显式固定运行器 git 换行策略并打印生效值；`go mod verify` + `go mod tidy -diff` + `go vet ./...` + `go test ./... -count=1 -timeout 20m`。workflow 外部命令测试按平台取 `cmd /c` 或 `sh -c`，两平台都覆盖 |

Go 版本策略：`go.mod` 的 `go` 指令是可构建的最低版本；升级该指令必须同步改动依赖与代码，并在 PR 中说明。

测试的换行策略依赖：所有测试对 `core.autocrlf` 要么显式设置（仓库级），要么用 `TrimSpace`/字节级断言，不依赖运行器全局配置；CI 用两种全局取值各跑一遍以固化该性质。`asset_versions.eol_policy` 记录建索引时的 `core.autocrlf`（`true`/`false`/`input`/`unset`），`asset info` 可查看。

测试覆盖：错误码退出码契约、枚举与状态迁移、路径规范化、URL scrub、Manifest 校验与哈希、迁移（含部分唯一索引/外键/不可变版本约束）、
init 幂等与隔离、project 全流程、source 本地仓库同步、资产索引与跨源冲突、安装 dry-run/安装/重复安装冲突、
修改文件卸载保护（退出码 8）、trust 阻断（退出码 8）、不可变版本违规（退出码 5）、DB 删除后重建与边车保留、`--yes` 不可越权；asset update（dry-run/变更 diff/增删文件/漂移保护）、operation list/info（journal 重放）/recover（判定表与崩溃模拟）；workflow 登记与外部调用（dry-run、未授权 EXECUTE_AUTH_REQUIRED、授权 digest 绑定、执行结果与失败记录；PATH 上的脚本垫片 executor：Windows `.cmd` / POSIX 脚本）；MCP 配置合并（TOML 合并保留用户字段、env 引用不展开、修改保护 exit 8、overwritten 卸载还原）；autocrlf 换行契约（同一提交 CRLF/LF 两种 checkout 的 content_hash 必不同、eol_policy 记录、CRLF 字节原样安装且卸载不误报漂移）；多平台 Adapter（注册表与 Spec、HOME layout 探测、WorkBuddy/Trae/CodeBuddy 文件安装与卸载、JSON `mcpServers` 合并与漂移保护、DSH probe-only 拒绝安装、自动探测回落与未知 target 报错）；workspace restore（合法/非法备份与安全副本）；governance 新检查项（identity_conflict、项目声明漂移、backup_size、真 config 校验）；备份保留策略（按数量/字节清理、保护未结束 operation 的备份）；install 包单测（casefold 冲突、路径逃逸、dry-run）；MCP 配置回滚（--to-operation / --to-version / 回滚到首次安装移除条目）；workflow 缺失 executor 预检（退出码 7 且不产生操作）；environments 快照落库与 governance 的 agent_env 检查；`asset sync` 别名；config_merge 漂移检查无误报；平台适配修正（trae-cn 拆分、CodeBuddy 多候选路径/项目级 `.mcp.json`/JSONC 合并、DSH 技能安装与 MCP 拒绝、mcp_shadowed 治理）；file_tree 回滚重构（不可变快照清单、Git 版本物化增删文件、漂移确认、回滚后可更新/卸载、installation info 快照可回滚标注）；跨进程写锁（持锁拒绝 exit 6、强杀持锁进程后立即释放、config 合并加锁、recover 活跃锁保护、write_locks 治理）；备份收口与轮转（ops/config/db 布局、protect_globs、db/pre-restore 份数、audit_events）。0.1.2 缺陷回归（同内容新提交幂等同步、多版本单行列表/冲突、project_id 解析与治理 MCPSpecOf 修复、卸载拒绝无残留 Operation、多资产安装根隔离、边车按资产隔离/卸载清理、空目录清理）；0.2.0 体验（错误 hints、add/remove/update/status/ls/search 意图命令三态语义、URL 信任门禁 `--trust`、配置就近发现与 `AGENTHUB_CONFIG`/`AGENTHUB_NO_LOCAL_CONFIG`、自动同步 TTL、无参数引导）。

## 许可

MIT，见 `LICENSE`。
