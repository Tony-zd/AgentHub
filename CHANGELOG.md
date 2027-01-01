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
- 测试：错误码契约、枚举状态机、路径、URL scrub、Manifest 哈希、迁移约束、CLI 全流程、故障注入（路径穿越、不可变违规、DB 重建、--yes 越权）
