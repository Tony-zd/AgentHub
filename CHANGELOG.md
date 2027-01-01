# Changelog

## 0.1.0-dev (2027-01-01)

### Added
- CLI 骨架：init / version / workspace / doctor / project / asset / installation / env / governance
- 契约冻结包：枚举字典与状态迁移（02 §4）、错误码 32 条 + 退出码映射（08 §8, ADR-011）、pathnorm（04 §7）、urlscrub（05 §8）
- SQLite schema v1：09 §3 DDL（部分唯一索引、不可变版本唯一索引、norm_target_path、WAL + synchronous=FULL）
- Project Registry：注册/列表/详情/更新/重定位/移除/doctor，项目声明与本地覆盖合并
- Asset Source：Git 来源注册（URL userinfo 拒绝）、trust、同步、快照（revision + revision_kind）
- Asset Registry：Manifest 解析校验（kind: asset）、发现规则、content_hash v1、跨源冲突标记
- Installer：dry-run / backup / 同卷 staging / apply / post-validate / commit / 边车文件 / rollback / 卸载保护
- Codex Adapter：探测契约（ENV_UNAVAILABLE 不猜路径）、目标路径解析
- `asset update`：漂移检查（--confirm）、变更 diff（changed/added/removed）、备份、同卷 staging/apply/post-validate、更新既有 Installation 并重写边车、失败回滚（06 §7）
- `operation list|info|recover`：操作列表与 journal 重放；recover 按 08 §3.1 判定表执行（mark_failed / complete_commit / rollback_from_backup / write_sidecar / 需人工 exit 9）
- `workflow list|info|run`：资产索引时登记 type=workflow 资产（executor/entrypoint/requirements）；run 需单次 Execute 授权（--authorize --digest 绑定命令哈希，未授权 EXECUTE_AUTH_REQUIRED exit 8）；执行记录为 workflow_run Operation + 审计；非零退出记录 failed
- 迁移 v2：扩展 operations.operation_type 增加 workflow_run（重建表，迁移期间开关外键）
- MCP 配置合并：`placement=config_merge` + `operation_type=config_write`；TOML 合并保留用户其它 Server 与自定义字段；只删/改托管键（command/args/env）；env `${VAR}` 引用保持原文不展开；同卷临时文件 + rename 原子写；写入前备份到 `.agenthub-backups/`；修改保护（--confirm）；overwritten 卸载还原用户原定义；`asset install/update/uninstall` 按类型/placement 自动分支
- 测试：错误码契约、枚举状态机、路径、URL scrub、Manifest 哈希、迁移约束、CLI 全流程、故障注入（路径穿越、不可变违规、DB 重建、--yes 越权）
- CI（`.github/workflows/ci.yml`）：ubuntu 作业执行 `scripts/check-go-mod.sh`（go 指令格式、工具链 ≥ 声明版本、禁止本地路径 replace、`go mod verify`、`go mod tidy -diff`、gofmt、`go vet`、本机与 linux/amd64 构建，`GOTOOLCHAIN=local` + `CGO_ENABLED=0`）；windows 作业执行 `go mod verify` + `go mod tidy -diff` + `go vet` + 全量 `go test`（限定 30 分钟超时）
- 全仓 `gofmt -w cmd internal` 对齐（30 个文件常量块/注释格式），使 gofmt 门禁可用
