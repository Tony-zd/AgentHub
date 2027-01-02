# Changelog

## 0.2.0 (2027-01-02)

### Added
- 意图命令（porcelain，旧 plumbing 命令行为保持不变）：`agenthub add <asset-id | git-url>`（解析/注册/同步/信任/安装一步完成；非 TTY 默认只输出 plan 并提示 `--yes`，交互模式 plan+确认；已安装同资产走更新语义或输出 up-to-date；多来源歧义退出码 5 并列出候选）、`agenthub remove <asset-id>`（plan/确认，修改文件交互可确认“保留并释放”）、`agenthub update [asset-id] [--all]`、`agenthub status`（安装记录 + 操作汇总 + 治理结论）、`agenthub ls [--all]`、`agenthub search [query]`、无参数 `agenthub`（未初始化给 3 步引导；已初始化输出状态总览）
- 安全约束：`--yes` 从不授予来源信任；URL 流程必须先交互确认或显式 `--trust`，非交互拒绝并返回 `SECURITY_BLOCKED`（退出码 8），新注册但未获信任的来源会被移除（不留 pending 状态）
- 错误 `hints`：JSON 信封 `error.hints` 与文本模式 `hint:` 行（CLI 层按错误码与 details 生成：漂移保护、未信任来源、多来源歧义、环境不可用、不可变违规、Execute 授权 digest、写锁冲突、回滚不可用等）；不改变既有错误码与退出码
- 配置就近发现：`--config` > `AGENTHUB_CONFIG` > 向上查找 `.agenthub/config.yaml`（可用 `AGENTHUB_NO_LOCAL_CONFIG=1` 关闭）> 默认路径；`workspace info` 与 `init` 输出/使用同一解析顺序并展示 `config_path/config_source`
- 自动同步：`search`、`ls --all` 对过期（默认 24h）或未知状态的**已信任已启用**来源自动 sync；`add` 解析失败时强制同步可信来源重试；同步失败只给 warning 不覆盖旧索引；配置项 `sync.auto`（默认 true）、`sync.ttl_hours`（默认 24）
- 测试：意图命令三态语义、URL 信任门禁、`remove` 计划/确认/漂移、`update --all`、`status`/`ls`/`search`、配置发现优先级与关闭开关、自动同步 TTL 与关闭、无参数入口、`confirmDecision` 表驱动单测、错误 hints
- Windows CLI 安装脚本 `scripts/install-cli.ps1`：把 `bin/agenthub.exe` 安装到 `%LOCALAPPDATA%\Programs\agenthub\agenthub.exe`（稳定位置，不依赖仓库路径）、幂等写入用户 PATH、广播 `WM_SETTINGCHANGE` 并验证安装结果；README / 使用手册同步（构建产物不入库，不再声称附带二进制）
- `agenthub version` 版本常量与 CHANGELOG 对齐为 `0.2.0`
- PATH 清理脚本 `scripts/clean-windows-path.ps1`（`-Scope Machine|User`、`-RemovePath`、`-Apply`）：默认只预览；写回前备份到 `%TEMP%`，保留注册表值类型（Machine 的 `REG_EXPAND_SZ` 不展开 `%SystemRoot%` 等变量重写），按展开后路径判重（`%SystemRoot%\system32` 与 `C://WINDOWS//system32` 视为重复，保留首项与原有优先级），写后广播 `WM_SETTINGCHANGE`

### Changed
- 根命令无参数行为改为引导/状态总览（此前打印 help）；`agenthub --help` 仍显示完整帮助并区分 Quick commands (intent) 与 Plumbing commands

## 0.1.2 (2027-01-02)

### Fixed
- 资产版本不可变判定改为按内容比较（`content_hash` + `manifest_hash`）：仓库新增与资产无关的提交不再误报 `ASSET_VERSION_IMMUTABLE_VIOLATION`；同版本内容变化仍拒绝（退出码 5）；内容一致的幂等同步会刷新该版本 `revision/commit_sha` 以保持 Git 对象可达
- `asset list / search / info` 每个 `(asset, source)` 只返回最新版本一行；跨源冲突按 distinct `source_id` 判定（同源多版本不再误标 `[CONFLICT]`）；`governance asset_index` 计数恢复为资产数
- `--scope project` 安装时把 `--project`（路径或 ID）解析为已登记项目 ID 写入 `installations.project_id`（未登记报错并提示 `project add`）；治理检查兼容历史把路径写入 `project_id` 的数据
- 修复治理检查 `mcp_shadowed_*` 与 `sidecar` 在项目级 config_merge 下误报：`MCPSpecOf` 返回值顺序（`format, section`）使用错误
- 被安全策略拒绝的卸载不再残留 `planned` Operation：漂移检查前移到创建 Operation 之前
- 多资产可在同一平台技能根下并存：`installations.target_path` 改为资产安装根 `<技能根>/<assetID>/`（修复第二个资产安装触发 `ux_installation_active` 唯一索引冲突）；写锁、边车、装卸寻址同步按资产目录隔离
- file_tree 边车从共享技能根移至各资产目录（`<资产目录>/.agenthub-installation.json`），多资产互不覆盖；卸载时清理属于本安装的边车并移除清空后的资产目录
- 回滚/更新删除新增文件后清理其遗留的空目录（如 `refs/`）
- 文档：明确 `asset uninstall --confirm` 对用户修改过的文件是“保留并释放托管（release）”，不是删除

## 0.1.1 (2027-01-02)

### Added
- 平台适配修正（官方文档 + 本机核证）：新增 `trae-cn`（国内版 `~/.trae-cn/skills`，与 `trae` 国际版拆分）；CodeBuddy MCP 多候选路径（用户级 `.codebuddy/.mcp.json` 优先、项目级根 `.mcp.json` 优先，规则同客户端“只读第一个存在的文件”）；JSONC 词法状态机解析（注释/尾随逗号/BOM，字符串内 `https://` 不受影响）与 `writeConfigAtomic` 改用 `os.CreateTemp` 避免临时名撞车；Trae 项目级 MCP 手动开关、CodeBuddy 项目级 MCP 首次审批在安装结果中给出 warnings
- DSH 技能文件式接入：`~/.dsh/skills`（项目级 `.dsh/skills`）走 `file_tree`，`config_merge` 对其返回 `ENV_UNAVAILABLE` 并提示 Cordis bundle 机制（来源：本机安装包 `@deepseek-ai/dsh-skill-filesystem` 源码，默认 `watch=true` 热监听）
- governance 新增 `mcp_shadowed_<asset>`（托管条目是否写入客户端实际生效文件；CodeBuddy LOCAL 作用域 `~/.codebuddy.json` 覆盖检测）与 `write_locks`（当前持锁者报告）
- file_tree 回滚重构：`backups/snapshots/<opID>.json` 不可变安装快照清单（install/update/rollback 每次提交写入）；回滚复用 Update 执行引擎，按目标 Git commit 用临时 worktree 物化完整文件集（恢复被删文件、移除新增文件、同卷 staging、post-validate、更新既有 Installation 保持 `installed` 并重写边车与快照）；`asset rollback` 新增 `--confirm` 漂移确认；`installation info` 输出 `snapshots` 与 `rollback_available` 标注
- 跨进程写互斥锁（06 §10）：`internal/infrastructure/lockfile`（Windows `LockFileEx` 高偏移单字节锁 / Unix `flock`，进程 kill 后内核自动释放）；接入 install/update/uninstall/rollback/config_merge 读写改写与 recover/source sync；recover 对活跃持锁目标跳过不误补偿；锁冲突返回 `TARGET_FILE_LOCKED`（退出码 6）并带持锁者 pid/op；配置项 `security.lock_timeout_ms`（env `AGENTHUB_LOCK_TIMEOUT_MS` 可覆盖）
- 备份收口与轮转：`backups/ops/<opID>/`、`backups/config/<opID>.<ext>`、`backups/db/`（迁移备份与 pre-restore 安全副本）；`security.backup_protect_globs`、`backup_db_keep`（默认 5）、`backup_pre_restore_keep`（默认 3）；清理写 `audit_events`（`backup_pruned` / `backup_budget_exceeded`）；兼容旧 `.agenthub-backups/` 与 `backups/<opID>/` 读取
- config_merge 边车按 server 唯一命名 `.agenthub-mcp-<server>.json`（修复多 server 共用同一配置文件时边车互相覆盖）；卸载时删除对应边车；recover 边车补齐按 placement 识别
- 测试：CodeBuddy 候选优先级/项目级 JSONC 端到端、trae-cn、DSH 技能安装与 MCP 拒绝、回滚版本差异与漂移确认/未知版本、写锁阻塞/释放与强杀释放、config 备份收口与边车命名、备份轮转覆盖 config/db/保护通配/审计

### Fixed
- 修复 `writeSidecar` 写 `0o444` 只读文件后再次更新时写边车失败（Windows ACCESS_DENIED 被静默吞掉）的问题
- 修复 `RollbackConfig` 回滚后把唯一 active Installation 置 `rolled_back` 导致后续 update/uninstall 失效的问题（条目仍在时保持 `installed` 并回退版本与托管哈希）
- 修复 file_tree 回滚的启发式寻址（`findBackupForVersion` 忽略版本参数、`findLatestBackup` 跨资产串扰、只拷贝备份目录不处理新增/删除文件）
- 移除旧 `.agenthub-backups/` 在用户配置目录/项目目录的写入（避免敏感配置快照散落或被误提交）

## 0.1.0 (2027-01-01)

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
- 迁移 v3：`asset_versions.eol_policy` 记录建立版本索引时 checkout 生效的 `core.autocrlf`（`true`/`false`/`input`/`unset`）；`source sync` 读取并随版本写入；`asset info`/`asset list` 输出 `eol_policy`
- 修复：迁移备份文件名固定导致同一次进程内连续执行多个待升级迁移时 `VACUUM INTO` 撞名失败；改为 `agenthub-backup-<UTC 纳秒时间戳>.db`，`Backup` 返回生成路径，并补"连续两次备份文件名不同"断言
- 测试（Windows cmd / 跨平台）：workflow 外部命令测试按平台取解释器（Windows `cmd /c`，POSIX `sh -c`）；新增 PATH 垫片 executor 测试（Windows `.cmd`、POSIX 可执行脚本）覆盖 npm 全局安装 CLI 的真实形态与退出码传递
- 测试（git autocrlf）：新增 `autocrlf_test.go`（同一提交在 `core.autocrlf=true/false` 下 content_hash 必须不同、`eol_policy` 记录、CRLF 字节原样安装、卸载不误报漂移、再同步幂等）与 `effectiveEOLPolicy` 单测（unset/true/false/input）
- CI：`test` 作业改为 ubuntu + windows 矩阵，显式固定 `core.autocrlf` 为 `false` / `true` 并打印生效值；双平台跑全量测试
- 多平台 Adapter 骨架（v0.2.1 方向修订）：删除 Codex 专属包，新增 `internal/adapters/agent` 注册表 + 声明式平台 Spec（`workbuddy` / `trae` / `codebuddy` / `codex` / `dsh`）；目标解析顺序 `--target` → `defaults.agent` → 自动探测（`workbuddy > trae > codebuddy > codex > dsh`），探测不到返回 `ENV_UNAVAILABLE` 且不猜路径；`env list|inspect|doctor` 输出全平台（含 `probe_only`/`capabilities`/`config_format`/`config_section`）；测试注入 `AGENTHUB_<PLATFORM>_SKILLS_OVERRIDE`/`_CONFIG_OVERRIDE`/`_HOME_OVERRIDE`（`AGENTHUB_CODEX_SKILLS_OVERRIDE` 兼容）
- DSH（DeepSeek Harness）以 probe-only 接入：本机 `~/.dsh` 只发现 cordis 插件层、模型配置与 `community_market`，未发现文件式 skill/MCP 约定；`env list` 标记 `probe_only=true`，安装/配置写入返回 `ENV_UNAVAILABLE`
- `config_merge` 泛化：按 Adapter 声明的 `format(toml|json)` + `section(mcp_servers|mcpServers)` 读写；JSON 解析用 `UseNumber` 保留数字与其它字段，保留其它 Server 与 `fromGalleryId` 等自定义字段；备份扩展名随格式（`.agenthub-backups/<opID>.toml|.json`）；卸载/更新按安装记录 `target_agent` 还原形态（兼容历史 Codex 记录）；`asset install --target` 默认值由 `codex` 改为空（自动探测），`defaults.agent` 默认空
- 修复：测试助手 `runCLI` 在 Windows 匿名管道约 4KB 缓冲下，命令输出较大 JSON（如新增 capabilities 后的 `env list`）会写端阻塞死锁；改为执行期间并发读管道
- `workspace restore --from <backup>`（09 §6/§7 恢复入口）：只读校验备份（SQLite + schema_migrations 且版本不超前）→ 当前库另存 `<db>.pre-restore-<ts>` → 清 WAL/SHM → 同卷原子替换 → 打开并迁移验证；非法备份拒绝且不改动现有数据（退出码 3）
- Governance 补齐 10 §7：`config_schema` 真校验（`Config.Validate()`）、`source_path_*`（已同步来源本地目录存在）、`identity_conflict`（跨源同 ID）、`project_declaration_*`（项目声明资产未安装）、`backup_size`（对比 `backup_max_bytes`）
- 备份保留策略落地（ODR-007）：`PruneBackups` 在 install/update 提交后按 `backup_max_count`（默认 10）与 `backup_max_bytes`（默认 2GiB）清理 `backups/<opID>/`，跳过被 `installation_files.backup_ref` 引用或对应 operation 未结束的备份，至少保留最新 1 个
- `internal/application/install` 包单测（此前 0 个）：BuildInstallPlan 的 PATH_CASEFOLD_COLLISION、PATH_ESCAPE_DETECTED、dry-run 零副作用；移除 `fault_test.go` 中声称"已由 install 单测覆盖"却不存在的虚假 skip
- LICENSE（MIT）与版本号 `0.1.0`
- 测试：`internal/adapters/agent` 单测（注册表顺序、能力声明、HOME 布局探测、`%APPDATA%` 候选解析、probe-only 拒绝、Codex override 兼容）；`internal/cli/agents_test.go`（env list/inspect、未知平台、WorkBuddy/Trae/CodeBuddy 安装卸载、JSON `mcpServers` 合并与漂移保护、DSH 拒绝安装、自动探测 target）
- MCP 配置回滚（config_merge）：`UpdateConfig` 写入前备份配置到 `.agenthub-backups/<opID>.<ext>`；新增 `RollbackConfig`，`asset rollback` 按 placement 自动分流，支持 `--to-operation`（指定操作前的配置备份）、`--to-version`（查找 `from_version` 匹配的更新备份）与缺省（最近一次更新）；只替换托管键 `command/args/env`，保留其它 server 与自定义字段，Installation 置 `rolled_back`
- workflow executor 预检：授权通过后、创建 Operation 前检查 executor 是否在 PATH；缺失返回 `ENV_UNAVAILABLE`（退出码 7），不产生执行记录
- environments 快照落库：`env list` / `inspect` / `doctor` 将探测结果 upsert 到 `environments` 表（`detected`/`version`/`snapshot`/`checked_at`）；`governance check` 新增 `agent_env_<id>` 检查（活跃安装的目标平台需 detected 且非 probe-only）
- `asset sync` 接入真实同步（等价于 `asset source sync --all`），移除占位命令 `newAssetSimpleCmd`
- 测试：MCP 配置回滚 3 例（按操作/按版本/回滚到首次安装）、workflow 缺失 executor 预检、env 快照持久化与 governance agent_env、`asset sync` 别名
- 修复：governance 的 file_drift 检查此前对 config_merge 条目用整份配置文件哈希对比 installed_sha256（托管键哈希），会必然误报漂移；改为按平台格式读回托管条目计算哈希
- 测试：新增 config_merge 治理无假漂移用例
