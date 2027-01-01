# AgentHub — Personal AI Workspace Manager

AgentHub 是运行于个人 Windows 设备上的 **AI 资产与工作流管理器**（CLI 优先）。
它统一登记个人项目、连接多个 Git 资产来源、索引跨项目可复用资产（Skill / Rule / Prompt / MCP / Workflow 等），
并通过适配器把资产**托管式**安装到指定 Agent 环境（首个适配器：Codex）。

> AgentHub 是管理控制平面，不是新的 AI Agent；不替代 Git、OpenSpec、Spec Kit、UFG 或具体 Agent 产品。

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
| 工作区 | `init` `version` `workspace info\|validate` `doctor` | 已实现 |
| 项目登记 | `project add\|list\|info\|update\|relocate\|remove\|doctor` | 已实现 |
| 资产来源 | `asset source add\|list\|info\|sync\|enable\|disable\|remove\|trust` | 已实现 |
| 资产索引 | `asset list\|search\|info\|validate`（Manifest 校验、content_hash v1、跨源冲突标记） | 已实现 |
| 安装生命周期 | `asset install\|update\|uninstall\|rollback`（dry-run / 事务 / 备份 / 边车文件；MCP 走 `placement=config_merge` 配置合并） | 已实现 |
| 安装查询 | `installation list\|info`、`operation list\|info\|recover` | 已实现 |
| 环境 | `env list\|inspect\|doctor`（Codex Adapter） | 已实现 |
| Workflow | `workflow list\|info\|run`（登记、外部调用、单次 Execute 授权） | 已实现 |
| 治理 | `governance check\|report` | 已实现 |
| 待补 | `workflow` 的更多 executor；`rollback` 对 config_merge 的历史快照寻址 | 待实现 |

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

## 仓库结构

```text
cmd/agenthub/                 CLI 入口（错误→退出码单点收口）
internal/
  cli/                        Cobra 命令树、JSON envelope、集成测试
  config/                     config.yaml 加载/默认值/校验
  domain/                     枚举字典、Manifest 解析与哈希
  errors/                     错误码表与退出码映射
  application/                project / source / asset / install / governance 服务
  adapters/agent/codex/       Codex Adapter（探测契约、目标路径解析）
  infrastructure/             database / journal / pathnorm / urlscrub
scripts/check-go-mod.sh       Go 版本与模块门禁（本地与 CI 共用）
.github/workflows/ci.yml      CI：ubuntu 门禁 + windows 测试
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
| `tests (windows)` | windows-latest | `go mod verify` + `go mod tidy -diff` + `go vet ./...` + `go test ./... -count=1 -timeout 20m`（测试用 `cmd` 执行外部命令，故需 Windows） |

Go 版本策略：`go.mod` 的 `go` 指令是可构建的最低版本；升级该指令必须同步改动依赖与代码，并在 PR 中说明。

测试覆盖：错误码退出码契约、枚举与状态迁移、路径规范化、URL scrub、Manifest 校验与哈希、迁移（含部分唯一索引/外键/不可变版本约束）、
init 幂等与隔离、project 全流程、source 本地仓库同步、资产索引与跨源冲突、安装 dry-run/安装/重复安装冲突、
修改文件卸载保护（退出码 8）、trust 阻断（退出码 8）、不可变版本违规（退出码 5）、DB 删除后重建与边车保留、`--yes` 不可越权；asset update（dry-run/变更 diff/增删文件/漂移保护）、operation list/info（journal 重放）/recover（判定表与崩溃模拟）；workflow 登记与外部调用（dry-run、未授权 EXECUTE_AUTH_REQUIRED、授权 digest 绑定、执行结果与失败记录）；MCP 配置合并（TOML 合并保留用户字段、env 引用不展开、修改保护 exit 8、overwritten 卸载还原）。

## 许可

MIT（待许可证文件补充）
