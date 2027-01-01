# AgentHub — Personal AI Workspace Manager

AgentHub 是运行于个人 Windows 设备上的 **AI 资产与工作流管理器**（CLI 优先）。
它统一登记个人项目、连接多个 Git 资产来源、索引跨项目可复用资产（Skill / Rule / Prompt / MCP / Workflow 等），
并通过适配器把资产**托管式**安装到指定 Agent 环境（WorkBuddy / Trae / CodeBuddy 优先，Codex 兼容，DSH 仅探测）。

> AgentHub 是管理控制平面，不是新的 AI Agent；不替代 Git、OpenSpec、Spec Kit、UFG 或具体 Agent 产品。

完整使用手册（步骤、注意点与限制）：[docs/manual.md](docs/manual.md)。

## 快速开始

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
| 环境 | `env list\|inspect\|doctor`（多平台 Adapter：WorkBuddy / Trae / CodeBuddy / Codex 兼容 / DSH 探测） | 已实现 |
| Workflow | `workflow list\|info\|run`（登记、外部调用、单次 Execute 授权） | 已实现 |
| 治理 | `governance check\|report` | 已实现 |
| 待补 | `workflow` 的更多 executor；DSH 资产落点接入；跨进程写互斥锁 | 待实现 |

## 支持的 Agent 平台（Adapter）

目标环境以国内平台为主，Codex 为兼容适配器，DSH 暂为探测型（probe-only）：

| 平台（`--target`） | 用户级技能目录 | MCP 配置 | 配置形态 | 状态 |
|---|---|---|---|---|
| `workbuddy` | `~/.workbuddy/skills/<id>/SKILL.md` | `~/.workbuddy/mcp.json` | JSON `mcpServers` | 本机已核实（用户级） |
| `trae` | `~/.trae/skills/<id>/SKILL.md` | `%APPDATA%/Trae CN/User/mcp.json`（另有 Trae 通道） | JSON `mcpServers` | 本机已核实（用户级） |
| `codebuddy` | `~/.codebuddy/skills/<id>/SKILL.md` | `~/.codebuddy/mcp.json` | JSON `mcpServers` | 本机已核实（用户级） |
| `codex` | `~/.codex/skills/<id>` | `~/.codex/config.toml` | TOML `mcp_servers` | 兼容适配器 |
| `dsh` | 未发现约定 | 未发现约定 | — | 仅探测（`probe_only=true`，安装返回 `ENV_UNAVAILABLE`） |

- 解析顺序：`--target` 显式 → `defaults.agent` 配置 → 按 `workbuddy > trae > codebuddy > codex > dsh` 自动探测第一个已探测且非 probe-only 的平台；探测不到返回 `ENV_UNAVAILABLE`（退出码 7），不猜路径。
- 路径与配置形态集中在 `internal/adapters/agent/specs.go`；项目级目录为约定（待实测）。
- 测试注入：`AGENTHUB_<PLATFORM>_SKILLS_OVERRIDE` / `_CONFIG_OVERRIDE` / `_HOME_OVERRIDE`（`AGENTHUB_CODEX_SKILLS_OVERRIDE` 保持兼容）。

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
- **多平台 Adapter**：`internal/adapters/agent`（07 §3，注册表 + 平台 Spec；WorkBuddy / Trae / CodeBuddy 一等、Codex 兼容、DSH probe-only）

## 仓库结构

```text
cmd/agenthub/                 CLI 入口（错误→退出码单点收口）
internal/
  cli/                        Cobra 命令树、JSON envelope、集成测试
  config/                     config.yaml 加载/默认值/校验
  domain/                     枚举字典、Manifest 解析与哈希
  errors/                     错误码表与退出码映射
  application/                project / source / asset / install / governance 服务
  adapters/agent/             多平台 Adapter 注册表 + 平台 Spec（workbuddy/trae/codebuddy/codex/dsh）
  infrastructure/             database / journal / pathnorm / urlscrub
scripts/check-go-mod.sh       Go 版本与模块门禁（本地与 CI 共用）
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
修改文件卸载保护（退出码 8）、trust 阻断（退出码 8）、不可变版本违规（退出码 5）、DB 删除后重建与边车保留、`--yes` 不可越权；asset update（dry-run/变更 diff/增删文件/漂移保护）、operation list/info（journal 重放）/recover（判定表与崩溃模拟）；workflow 登记与外部调用（dry-run、未授权 EXECUTE_AUTH_REQUIRED、授权 digest 绑定、执行结果与失败记录；PATH 上的脚本垫片 executor：Windows `.cmd` / POSIX 脚本）；MCP 配置合并（TOML 合并保留用户字段、env 引用不展开、修改保护 exit 8、overwritten 卸载还原）；autocrlf 换行契约（同一提交 CRLF/LF 两种 checkout 的 content_hash 必不同、eol_policy 记录、CRLF 字节原样安装且卸载不误报漂移）；多平台 Adapter（注册表与 Spec、HOME layout 探测、WorkBuddy/Trae/CodeBuddy 文件安装与卸载、JSON `mcpServers` 合并与漂移保护、DSH probe-only 拒绝安装、自动探测回落与未知 target 报错）；workspace restore（合法/非法备份与安全副本）；governance 新检查项（identity_conflict、项目声明漂移、backup_size、真 config 校验）；备份保留策略（按数量/字节清理、保护未结束 operation 的备份）；install 包单测（casefold 冲突、路径逃逸、dry-run）；MCP 配置回滚（--to-operation / --to-version / 回滚到首次安装移除条目）；workflow 缺失 executor 预检（退出码 7 且不产生操作）；environments 快照落库与 governance 的 agent_env 检查；`asset sync` 别名；config_merge 漂移检查无误报。

## 许可

MIT，见 `LICENSE`。
