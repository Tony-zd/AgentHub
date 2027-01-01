# AgentHub 剩余未处理问题：逐项研究与解决方案

- 文档版本：v1.0
- 编写日期：2027-01-02
- 代码基线：`main` @ `cb63306b2129e6589b36f7dc493a2554006e83a9`（Gitee / GitHub 已同步）
- 关联设计包：`AgentHub-PRD-and-Detailed-Design-v0.2.0`（位于 `D:/Downloads/`）

## 0. 结论摘要与推进顺序

### 0.1 本轮已完成闭环的事项

原待办第 1 项「GitHub 推送积压、GitHub Actions 未跑到最新提交」**已在本轮闭环**：

- GitHub 网络恢复，`git push github main` 成功（`1a7a87e..cb63306`），`ls-remote` 核实 Gitee 与 GitHub 的 `refs/heads/main` 均为 `cb63306`。
- GitHub Actions `CI`（run id `53166162466`）在 `cb63306` 上已完成，结论为 `success`（此前 `1a7a87e` 也为 `success`）。
- 未采用 Git Data API 拼平行历史，两端提交 SHA 完全一致。

### 0.2 问题总表

| 编号 | 问题 | 优先级 | 研究后的定性变化 | 推荐方案 | 预估工作量 |
|---|---|---|---|---|---|
| P1 | `asset rollback`（file_tree）寻址与状态恢复缺陷 | **P0** | 比原记录严重：`findBackupForVersion` 忽略版本参数，回滚后无有效 Installation | 方案 A：不可变快照清单 + Git `commit_sha` 取内容，复用 `Update` 10 阶段引擎 | 2–3 天 |
| P2 | 跨进程写互斥锁缺失 | **P0** | 与 11 §4「并发写 + kill 持锁进程」必测项直接相关，当前无保护 | 方案 A：OS 句柄锁（Windows `LockFileEx` / Unix `flock`）+ 目标路径字典序加锁 | 2 天 |
| P3 | 平台路径与项目级配置契约偏差（WorkBuddy / Trae / CodeBuddy 刷新机制） | **P0/P1** | 官方文档证实多处现有路径错误：CodeBuddy 项目级 MCP 路径写错、Trae CN 技能目录遗漏 | 修正候选路径模型 + JSONC 解析 + 遮蔽治理检查 + 沙箱实测矩阵 | 2–3 天 |
| P4 | DSH 资产 / MCP 格式未锚定（probe-only） | **P1** | 从本机 `app.asar` 源码证实 DSH **支持文件式技能**（带热监听），**MCP 走 bundle** 而非 `mcp.json` | 分两阶段：先接入 DSH Skill `file_tree`；MCP 单独立 `bundle` placement 设计 | 阶段1：0.5–1 天；阶段2：3–4 天 |
| P5 | 备份轮转覆盖不全与可回滚深度不一致 | **P1** | 除 `.agenthub-backups/` 与 `*.db` 外，还发现 `pre-restore` 副本不清理、配置边车互相覆盖、项目目录污染 | 分类目录收口 + 可回滚引用保护 + `protect_globs` + `audit_events` 记账 | 1.5–2 天 |
| P6 | 设计包 v0.2.0 与实现漂移 | **P2** | 涉及 02/06/07/08/09/10/12 及 `document-pack.json` | 另存 `v0.2.1` 目录（保留 v0.2.0 评审基线）并同步 README / manual | 1 天 |
| P7 | Archify 升级（3.3.5→3.5.0）、Architecture Diagnosis、三张图目视复核、手册与图 UFG 落点 | **P2（待用户授权）** | Archify 官方明确不自动安装；升级后需重跑 `finalize` 验证 schema | 备份后手动校验安装 → 沙箱重跑三图 → code-analysis → 确认后 UFG 归档 | 0.5–1 天（不含等待确认） |

**推荐实施依赖顺序**（避免返工）：

```text
第一批（正确性底座，先做）：
  P1 回滚机制重构 ──联动──> P5 备份收口与引用保护
  P2 跨进程写锁（独立模块，可与 P1 并行设计，最后接线到同一事务入口）
第二批（平台事实修正，直接收益高）：
  P4 阶段1（DSH Skill 接入）  →  P3（CodeBuddy/Trae-CN 路径修正 + JSONC + 治理）
第三批（收尾与文档/资产治理）：
  P4 阶段2（DSH MCP bundle，可选） → P6 设计包 v0.2.1 同步（必须在 P1–P5 代码定稿后做）
  P7（工具链与知识库归档，任意时点可独立进行，需用户确认项见 §7）
```

---

## 1. P0：`asset rollback`（file_tree）回滚机制缺陷

### 1.1 现状与代码证据（截至 `cb63306`）

原记录仅称「`asset rollback --to-version`（file_tree）是启发式」，深入核查 `internal/application/install/lifecycle_ops.go` 与 `lifecycle.go` 后，确认存在 5 处相互叠加的缺陷：

1. **版本寻址失效**：`findBackupForVersion(assetID, version)`（约 L294–297）完全忽略 `assetID` 和 `version`，直接 `return s.findLatestBackup()`。
2. **默认回退跨资产串扰**：`findLatestBackup()`（L299–321）扫描整个 `backups/` 根目录，按目录 `ModTime` 取全局最新目录，**不校验该备份属于哪个资产或哪个目标路径**。A 资产无参数回滚可能读到 B 资产的备份目录。
3. **备份内容不是完整快照，寻址语义混淆**：
   - `lifecycle.go` 的 `s.backup(plan, bakDir)` 只备份 `write_mode=overwritten` 的将被覆盖旧文件；首次安装创建（`created`）的文件不在 `backups/<opID>/` 中，update 新增的 `added` 文件也不在旧文件备份中。
   - 因此 `--to-operation <op>` 取 `backups/<op>/` 在语义上是「撤销 op 的覆盖」（undo），而不是 06 §8 要求的「回到该操作完成后的状态快照」（snapshot after op）；仅把备份文件复制回去，**不会删除回滚后多出来的新增文件，也补不齐当时新增的 `created` 文件**。
4. **恢复映射错位且无事务/日志保护**：`Rollback`（L239–267）用**当前** `installation_id` 的 `installation_files` 列表去拼 `snapDir/<relative_path>`。若历史版本比现在多文件或少文件，多余文件不会被清理、缺失文件 `os.ReadFile` 报错被 `continue` 静默跳过（`restored` 计数还可能为 0 却报 committed）。写入直接 `os.WriteFile`，不走同卷 staging，无逐文件 journal 记录，边车文件也不更新。
5. **回滚后托管状态断裂**：L268 仅执行 `UPDATE installations SET status='rolled_back' WHERE id=?`，不创建/恢复指向目标 `asset_version_id` 的有效 Installation。回滚后 `ActiveInstallation()` 返回 `no installed installation`，后续 `asset update` / `asset uninstall` 全部失效；`installation_files` 仍记录旧哈希，漂移检查立刻把刚回滚的文件判为 `managed_modified`。

> 附带发现（边车只读属性）：`writeSidecar`（`lifecycle.go:537`）以 `0o444` 写入 `.agenthub-installation.json`。Windows 下文件一旦带只读属性，后续 `Update` 再次 `os.WriteFile` 会返回 `ACCESS_DENIED`，而当前代码用 `_ = writeSidecar(...)` 吞掉错误，导致**更新成功后目标边车内容仍是旧版本**。修复方式：写前若文件存在先 `os.Chmod(p, 0o644)` 再写临时文件 rename，或写后 `Chmod`，且失败计入 `res.Warnings` 而非静默丢弃。

### 1.2 目标契约（对齐 06 §8）

- `--to-operation <op>`：回到 **op `<op>` 提交完成后** 的目标状态；计划中打印目标 `op-id`、版本、文件差异。
- `--to-version <ver>`：回到指定版本快照；无备份可用时返回 `ROLLBACK_SNAPSHOT_UNAVAILABLE`（退出码 6）并列出真实可用的 `available` 快照列表。
- 无参数：默认回到**当前安装之前的上一个成功快照**，计划中显式打印目标 `op-id`。
- 回滚本身是一条 `rollback` Operation（不删历史记录）；回滚前检查当前文件漂移，默认要求确认；`--yes` 不绕过漂移确认（与设计一致或要求显式 `--confirm`）。
- 回滚完成后，目标资产必须仍有一条 `status='installed'` 的活跃 Installation、`installation_files` 与目标快照一致、边车文件内容与磁盘一致，且后续 `update`/`uninstall` 可正常使用。
- `installation info` 对已被清理、不可回滚的快照必须显式标注不可回滚。

### 1.3 方案对比

#### 方案 A（常规稳妥，推荐先做）：不可变安装快照清单 + 从 Git `commit_sha` 取内容 + 复用 Update 执行引擎

1. **新增不可变快照清单（不建数据库新表，零迁移成本）**
   - 在 `commit` 与 `executeUpdate` 成功提交后，写入 `<backups>/snapshots/<opID>.json`：
     ```json
     {
       "operation_id": "op-...", "installation_id": "inst-...",
       "asset_id": "...", "workspace_id": "...", "target_path": "...", "target_agent": "...",
       "version": "1.2.0", "commit_sha": "<full-sha>", "content_hash": "...",
       "committed_at": "...", "result": "installed|updated",
       "files": [{"rel_path": "...", "target_path": "...", "sha256": "..."}]
     }
     ```
   - 同一份快照索引同时建立轻量查询函数 `listSnapshots(assetID, targetPath)`（按 `committed_at DESC, opID DESC` 排序，只读目录文件并在内存按资产/目标过滤；目录量受备份配额约束，无需新建表）。
2. **快照内容来源（双通道，优先 Git）**
   - 首选：资产的 `source_id` 对应本地 Git 缓存仓库（`asset_sources.local_path` 为工作树；需确认本地 clone 的 `.git` 位置），用 `git --git-dir=<gitDir> archive <commit_sha> -- <assetRelPath>` 或直接 `git cat-file` 读出目标版本 blob，按快照清单的文件清单导出到回滚 staging 目录。Git blob 内容天然与该 `commit_sha` 绑定，不受工作树后续 checkout 影响，也不受行尾 `core.autocrlf` 二次转换干扰（导出时使用原始 blob 字节，与安装时 `content_hash` 的 eol_policy 对齐）。
   - 兜底：若 `git cat-file -e <sha>` 不存在（源仓库被 force-push 后 GC 回收了 commit），检查备份链能否拼出完整文件集；拼不齐则返回 `ROLLBACK_SNAPSHOT_UNAVAILABLE` 并列出仍可完整恢复的快照。
3. **复用执行引擎，不再另写 `os.WriteFile` 循环**
   - 把 `executeUpdate` 中「差异计算 → 备份当前文件到 `backups/<rollbackOpID>/` → 同卷 staging → apply（含幂等键 journal）→ post-validate → DB/边车/镜像提交」抽成内部方法 `applyFileSet(...)`，`Update` 与 `Rollback` 共用。
   - 差异计算以「目标快照文件集」为期望态：目标有而当前无 → 新增；两边有但 sha256 不同 → 覆盖（先把当前文件备份进本次 rollback op 的 `backups/<rollbackOpID>/`，保证**回滚自身也可被回滚**）；当前 `installation_files` 有而目标无 → 删除（仅删托管文件，绝不删用户未托管文件，遵循 06 §9）。
   - DB 收尾二选一：
     - 新建一条 Installation 行（`asset_version_id` 指向目标版本的 `asset_versions.id`），旧行更新为 `status='rolled_back'`，并写 `operation_installations(rollbackOpID, newInstID)`。该方式天然避开 `ux_installation_active` 冲突（先提交新行前置 `updating`→`installed` 需在同一事务内把旧行改为 `rolled_back`），且保留完整版本轨迹，**推荐**。
     - `RollbackConfig`（`configmerge.go`）同步修正：回滚后不能简单把唯一活跃 Installation 置 `rolled_back` 了事；若目标是历史 `from_version`，应更新当前 Installation 的 `version`/`asset_version_id` 为目标版本并刷新 `installed_sha256`（或新建一行替换旧行，与 file_tree 策略一致），同时支持回滚到「首次安装前无该条目」状态（此时标记 `rolled_back` 合理，因为没有有效配置了）。

**优点**：不改变数据库 schema；快照元数据不可变、与具体资产/目标绑定；彻底解决「只备份被覆盖文件」导致的不完整回滚；回滚逻辑与 `Update` 共用 staging/journal/补偿，故障注入语义一致。
**缺点**：依赖本地 source cache 仍保留对应 Git commit 对象（force-push + GC 场景下降级或拒绝回滚）。

#### 方案 B（高效进阶）：内容寻址快照库（CAS）+ 完整树快照引用

1. 每次 install/update 提交后，把该 Installation 的**全部托管文件最终内容**按 sha256 存入 `<backups>/cas/<hash前2位>/<hash>`（已存在则只硬链接/引用，不重复写盘），快照清单只记录 `{rel_path -> sha256}`。
2. 回滚、`--to-version`、跨版本跳转**完全不依赖 Git 对象库**（抗 force-push、抗源仓库离线）。
3. 垃圾回收（GC）与问题 P5 联动：先标记所有「保留窗口内的快照 + 活跃 Installation + 未完成 Operation」引用的哈希集合，再扫描 CAS 删除未引用 blob；`backup_max_bytes` 按 CAS 实际占用 + 增量备份占用合并核算。

**优点**：回滚自包含、100% 可重现、多版本反复切换零网络/零 Git 开销、去重节省磁盘。
**缺点**：需要新增 CAS 目录布局、引用计数/标记清除 GC 和配额统计改造，工作量比 A 多约 1–2 天；早期若直接做 B 而回滚状态机本身未修好，仍是错上加错。

**推荐决策**：先实施 **方案 A** 把回滚正确性与状态闭环修对（预留 `snapshotStore` 接口隔离内容读取），后续若有离线/强抗 GC 诉求再无缝切换到 **方案 B**。

### 1.4 验收与测试用例（必须全部落地）

- 两个不同资产 A、B 先后安装到不同目录，对 A 执行无参数 rollback，绝不触碰 B 的目录与备份。
- 版本 `1.0.0`（文件 a.txt=old）→ 更新 `1.1.0`（a.txt=new，新增 b.txt，删除 c.txt）→ rollback `--to-version 1.0.0`：a.txt 恢复 old、b.txt 被移除、c.txt 按安装来源恢复（若 1.0.0 包含 c.txt 且当前被删则恢复），`installation_files`、边车、`backups/installations` 镜像三者一致。
- rollback 后再执行 `asset update` 升级回 `1.1.0` 成功，证明 active Installation 未断裂。
- rollback 自身可逆：连续两次 rollback（或 rollback 后再 rollback 到刚离开的版本）行为可预期。
- 手动篡改托管文件（制造漂移）后执行 rollback，未带确认参数时被拦截且不产生半成品文件。
- 清理掉目标快照备份后执行 `--to-version`，返回 `ROLLBACK_SNAPSHOT_UNAVAILABLE`（exit 6），`details.available` 只含仍可恢复的真实快照（不再返回假数据）。

---

## 2. P0：跨进程写互斥锁缺失

### 2.1 现状与设计差距

- 当前 `internal/infrastructure/database/migrations.go` 配置了 `MaxOpenConns(1)` 和 `_pragma=busy_timeout(5000)`，只能保证**单进程内** SQL 语句不并发使用同一连接、以及短暂 DB 写锁等待 5 秒。
- 安装器的临界区主体是**文件系统操作**（写 staging、替换目标文件、写 `backups/<opID>`、写 journal JSONL、提交后清理）。两个 `agenthub` 进程同时执行 install/update/rollback/recover 时：
  - 会各自往同一 `backups/<opID>` 无冲突（opID 不同）但目标文件互相覆盖，一方 `postValidate` 读到另一方写的内容而触发误判回滚；
  - journal 重放（`operation recover`）若在另一进程仍活跃时执行，会把活跃操作误判为中断并执行补偿回滚，**直接破坏正在写入的数据**。
- 设计契约 `06 §10` 明确要求：同一 Installation 同时只能有一个写 Operation；**OS 句柄锁为主**（进程退出由内核释放，不依赖残留清理）；多路径按规范化路径字典序加锁；记录 `pid + 启动时间 + operation_id`；不做自动抢占；`doctor` 报告。`11 §4` 必测项要求「两进程并发写同一目标路径 + 持锁进程被 kill：无交错、无死锁」。

### 2.2 方案对比

#### 方案 A（常规稳妥，推荐）：纯 OS 句柄文件锁（零新增第三方依赖）

利用 `go.mod` 已存在的间接依赖 `golang.org/x/sys v0.49.0`（转为直接依赖，`go mod tidy` 自动更新），`CGO_ENABLED=0` 下完全可用：

- 新建 `internal/infrastructure/lockfile` 包：
  - `lock_windows.go`：`windows.CreateFile` 打开锁文件（`FILE_SHARE_READ | FILE_SHARE_WRITE`，允许其它进程打开读取元数据但不能绕过句柄锁）→ `windows.LockFileEx`（flags 用 `LOCKFILE_EXCLUSIVE_LOCK | LOCKFILE_FAIL_IMMEDIATELY` 非阻塞尝试，外层按 100ms 间隔轮询至 `--lock-timeout` 或默认 5s 超时）。
  - `lock_unix.go`：`syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB)`，同样轮询超时。
  - 解锁：`UnlockFileEx` / `Flock(LOCK_UN)` + 关闭句柄。进程崩溃或被 `kill -9` / `taskkill /F` 时，**内核关闭句柄即自动释放锁**，无陈旧死锁。
- **锁文件位置与粒度**（两层）：
  1. **目标级锁**（默认，覆盖 install/update/uninstall/rollback/config_write/recover）：
     - 路径：`filepath.Dir(s.Cfg.ResolvedPaths().Database)/locks/targets/<sha256hex(canonCasefoldTargetPath)[:16]>.lock`。
     - 同一 Installation 的 `target_path` 唯一对应一把锁；config_merge 的 `target_path` 是配置文件本身，因此同一配置文件上的多个 server 合并操作也会被串行化（这是期望行为，避免两个进程同时改同一 `mcp.json` 丢更新）。
     - 多目标操作：先收集所有 `target_path`，经 `pathnorm.Canonical` + `Casefold` 后按**字典序排序去重**，依次加锁；释放时逆序解锁（严格对齐 06 §10 防死锁规则）。
  2. **全局元数据写锁**（覆盖 `source sync`、`asset sync`、数据库重建、`workspace restore`）：
     - 固定锁文件 `<dataDir>/locks/workspace-meta.lock`，与目标锁的获取顺序固定为「**先 workspace-meta（仅 sync/restore 类操作需要）→ 后按字典序 target locks**」，普通安装只拿 target locks，顺序单向不交叉。
- **锁文件元数据**：获得句柄锁后，`f.Truncate(0)` 并写入一行 JSON `{pid, process_started_at, operation_id, target_path, acquired_at}`，写后 `Sync()`。其它进程读取该文件仅用于诊断展示，**绝不凭文件内容是否存在判断锁是否占用**。
- **冲突错误码**：
  - 选择 1（推荐，零契约变更）：复用已有 `CodeTargetFileLocked`（`TARGET_FILE_LOCKED`），`details` 中写 `{"path": ..., "lock_kind": "agenthub_operation", "holder_pid": ..., "holder_operation_id": ..., "timeout_ms": ...}`，退出码沿用现有映射。
  - 选择 2：新增 `OPERATION_LOCK_BUSY` 码。语义更精确，但需同步改 `codes.go`、`codes_test.go`、设计文档 `08 §8` 与退出码映射表（ADR-011）。若无强需求，选 1。
- **接入点收口**：在 `internal/application/install` 的 `Install` / `Update` / `Uninstall` / `Rollback` / `UpdateConfig` / `UninstallConfig` / `RollbackConfig` / `Recover` 入口处统一 `release, err := s.acquireLocks(...)` + `defer release()`；`source.Service.Sync` 与 `database.RestoreBackup` 接入 `workspace-meta.lock`。CLI 层增加全局 `--lock-timeout`（默认 `5s`）。
- **doctor / governance / recover 行为**：
  - `doctor` 与 `governance check` 新增只读项 `write_locks`：遍历 `locks/targets/*.lock`，尝试非阻塞加锁——能加上说明当前无人持有（立即释放，不报异常）；加不上则读取文件内 pid/opID/acquired_at 报告「正在被 PID x 的 Operation y 持有」。不存在「残留锁文件误报」，也不要求用户手动删 lock 文件。
  - `operation recover` 在判定 `operation` 状态前必须先获取其 `target_path` 对应的 OS 锁：若获取失败（说明该 op 的写入进程其实还活着），返回 `TARGET_FILE_LOCKED` 拒绝 recover，防止误补偿活跃事务。
  - 不做自动抢占（不提供 `--steal-lock` 破坏文件正确性）。

**优点**：符合 06 §10 全部条款；内核释放无残留锁；零 CGO、无第三方新依赖；与 OS 杀进程/断电场景天然兼容。
**缺点**：非阻塞锁在锁冲突高时需等待超时；NFS/网络盘不适用（AgentHub 定位 Windows 本地控制平面，目标均在本地 NTFS，无影响）。

#### 方案 B（轻量但不完备的对照项）：`O_CREATE|O_EXCL` 锁文件 + 存活 PID 检测

用独占创建空文件占位，崩溃残留时检查 PID 是否存在再清理。
- **不推荐作为主方案**：Windows PID 复用快，强杀后易误判陈旧锁；仍需处理元数据文件截断与 TOCTOU 竞态。仅列出对比，若采用也必须建立在 OS 句柄锁之下做辅助诊断，不能单独替代。

### 2.3 测试用例

- 两子进程通过 stdin 屏障同时起跑 `asset install` / `asset update` 同一目标：一个成功，另一个在超时内收到 `TARGET_FILE_LOCKED` 或排队后串行成功（若超时 > 执行时长），**任何情况下不得出现两份混合文件内容或交错 JSONL**。
- 子进程持锁后被 `Process.Kill()` 强杀，主进程 1 秒内重新发起同目标 install：立即获得锁，无死锁、无陈旧锁拦截。
- 多目标（A、B 两个路径）逆序输入顺序请求加锁：实际加锁顺序仍严格按规范化路径字典序，并发两进程无死锁。
- 进程 A 正在执行缓慢安装时，进程 B 执行 `operation recover`：recover 拒绝执行且不修改 A 的文件。
- `go test ./...` 在 Windows `core.autocrlf=false/true` 矩阵下通过，`scripts/check-go-mod.sh` 通过（确认 `golang.org/x/sys` 转为 direct 后 `go mod tidy -diff` 干净）。

---

## 3. P0/P1：平台路径契约修正、JSONC 支持与项目级生效机制

原待办写的是「WorkBuddy/Trae/CodeBuddy 项目级目录与技能刷新机制未实机验证」。本轮结合官方文档与本机目录核查，发现**三处不是“待验证”而是“现有实现已写错/过时”**，若不修正，按当前代码安装后会直接不生效。

### 3.1 已证实的偏差与证据

| 平台 | 项目 | 当前 `specs.go` / 代码 | 官方文档 / 本机实证 | 影响 |
|---|---|---|---|---|
| CodeBuddy | 项目级 MCP 路径 | `ProjectConfigPath: ".codebuddy/mcp.json"` | CodeBuddy 官方《MCP 使用文档》：PROJECT 作用域只按优先级读 `<项目根目录>/.mcp.json`（推荐）→ `<项目根目录>/mcp.json`（已废弃），**`.codebuddy/` 目录树中没有 mcp.json**（官方 `.codebuddy` 目录结构文档确认） | **项目级 MCP 写入后 CodeBuddy 完全不读取（功能失效）** |
| CodeBuddy | 用户级 MCP 路径与优先级 | `ConfigCandidates: [".codebuddy/mcp.json"]` | 官方优先级：`~/.codebuddy/.mcp.json`（推荐）> `~/.codebuddy/mcp.json`（已废弃）> `~/.codebuddy.json`（旧版）；**不合并，只读第一个存在的文件**；都不存在时创建 `.mcp.json` | 本机恰好已存在 `~/.codebuddy/mcp.json` 时暂时能生效；一旦用户或新版 CLI 建了 `.mcp.json`，AgentHub 继续写旧文件即被静默忽略 |
| CodeBuddy | 文件格式与覆盖作用域 | `readConfigDoc` 用标准 `encoding/json` | 官方支持 **JSONC**（`//`、`/* */` 注释、尾逗号）；另有 LOCAL 作用域存于 `~/.codebuddy.json` 的 `projects.<workspace_path>.mcpServers`，优先级 `local > project > user`，且同作用域多文件不合并；项目级 MCP 首次连接需用户审批 | 带注释的 mcp.json 解析直接报错；local 同名条目会覆盖托管配置导致“装了但用的是另一个地址” |
| Trae（CN） | 全局技能目录与双通道混淆 | `trae` 只有一个：`UserSkillDirs: [".trae/skills"]` | Trae 国内版官方文档 `docs.trae.cn/work_skills`：全局技能在 `~/.trae-cn/skills`（国际版为 `~/.trae/skills`）；项目技能两版均为 `<项目根>/.trae/skills`。本机同时存在 `~/.trae-cn/skills` 与 `~/.trae/skills`，以及 `%APPDATA%/Trae CN/User/mcp.json` 和 `%APPDATA%/Trae` | 对 Trae 国内版做全局技能安装，落到了国际版目录（或探测目录取决于哪个先存在），CN 客户端看不到 |
| Trae | 项目级 MCP 默认关闭 | 写入 `.trae/mcp.json` 即视为成功 | Trae 官方 `docs.trae.cn/ide_add-mcp-servers`：「项目级 MCP」功能**默认关闭**，需用户在 `设置 > MCP` 手动打开开关后才加载 `.trae/mcp.json` | 项目级 MCP 合并成功但客户端不启用，用户无感知 |
| Trae | 项目技能禁用列表 | 未检查 | Trae 官方社区说明：禁用项目技能会在 `<项目>/.trae/skill-config.json` 记录 | 文件已安装但处于禁用态，应给出提示/治理告警而非报错假成功 |
| WorkBuddy | 项目级 MCP 路径 | `.workbuddy/mcp.json` | WorkBuddy 官方 `workbuddy.cn/docs/.../MCP-Guide` 明确为 `<项目目录>/.workbuddy/mcp.json`，用户级 `~/.workbuddy/mcp.json` | **路径正确**；需验证的是写入后是否热加载还是需重启/重连会话 |

### 3.2 代码改造方案

#### （1）路径候选模型重构（`internal/adapters/agent/agent.go` 与 `specs.go`）

当前 `ProjectConfigPath` 是单一字符串、`ConfigCandidates` 语义是「找到第一个已存在的」，无法同时表达「按优先级写第一个存在的文件，若都不存在则写最高优先级的新路径（且创建时不选已废弃项）」。统一抽象为：

```go
type ConfigFileRule struct {
    // 有序候选：读取与写入都按顺序检查“已存在”的第一个；全不存在时写入第一个（即最高优先级）。
    Candidates []string
}
```

- 用户级：`MCPConfigTarget` 遍历 `Candidates`（兼容 `HOME_OVERRIDE`、`%APPDATA%` 展开），**先找第一个已存在的**；都不存在返回第一个候选（与 CodeBuddy 官方写入规则一致）。探测状态 `p.ConfigPath` 也只报告第一个已存在的文件（因为客户端只读它，展示其它已存在但次优先的文件属于误导——可在 `env inspect` 详情中额外列出 `inactive_candidates`）。
- 项目级：新增 `ProjectConfigCandidates []string`，替代/兼容原 `ProjectConfigPath`（保留字段作为单候选兼容解析，或一次性迁移字段并改齐调用点）。解析逻辑同样「有已存在写第一个已存在，无则写 Candidates[0]」。
- 各平台 Spec 修正值：

| Spec ID | DisplayName | UserSkillDirs | ProjectSkillDir | ConfigCandidates（用户级，按优先级） | ProjectConfigCandidates（项目级） |
|---|---|---|---|---|---|
| `workbuddy` | WorkBuddy | `[".workbuddy/skills"]` | `.workbuddy/skills` | `[".workbuddy/mcp.json"]` | `[".workbuddy/mcp.json"]` |
| `trae-cn`（新增） | Trae（国内版） | `[".trae-cn/skills"]`（探测兼容读 `.trae/skills` 需分开记，写入默认 `.trae-cn/skills`） | `.trae/skills` | `["%APPDATA%/Trae CN/User/mcp.json"]`（macOS 对应路径保留为候选尾项） | `[".trae/mcp.json"]` |
| `trae` | Trae（国际版） | `[".trae/skills"]` | `.trae/skills` | `["%APPDATA%/Trae/User/mcp.json"]` | `[".trae/mcp.json"]` |
| `codebuddy` | CodeBuddy | `[".codebuddy/skills"]` | `.codebuddy/skills` | `[".codebuddy/.mcp.json", ".codebuddy/mcp.json", ".codebuddy.json"]`（注：`.codebuddy.json` 结构兼容 `mcpServers` 顶层，见官方文档） | `[".mcp.json", "mcp.json"]` |
| `codex` | Codex（兼容适配器） | `[".codex/skills"]` | `.codex/skills` | `[".codex/config.toml"]` | `[".codex/config.toml"]`（或按 Codex 项目级信任约定声明，未核实前保持） |

- 优先级顺序：国内目标优先的前提下，`workbuddy > trae-cn > trae > codebuddy > codex > dsh`；原 `target_agent='trae'` 的历史安装记录不受影响（`MCPSpecOf("trae")` 继续有效）。`--target` 帮助文本与 `defaults.agent` 校验列表同步加入 `trae-cn`。
- 环境变量覆盖：`envKey` 按 ID 自动生成 `AGENTHUB_TRAE_CN_HOME_OVERRIDE` 等（确认现有 `envKey` 函数对 `-` 是否转 `_`，若直接拼接则改为 `strings.ToUpper(strings.ReplaceAll(id, "-", "_"))`）。

#### （2）CodeBuddy JSONC 兼容（`configmerge.go`）

- **常规方案（第一步，零新依赖，推荐立即落地）**：实现 `stripJSONC(b []byte) []byte` 词法状态机：
  - 逐字节扫描并区分「普通代码态」「双引号字符串态（处理 `\"` 与 `\\` 转义）」；
  - 仅在普通代码态剥离 `//` 至行尾、`/* ... */` 块注释（把注释内容替换为空格/保留换行符，维持行列号不漂移，方便报错定位）；
  - 字符串态内的 `https://...` 原样保留（这是正则剥离最容易犯的错，必须用状态机）；
  - 去除 `}` 或 `]` 前紧邻的逗号（同样只在普通代码态操作）；
  - 处理 BOM（UTF-8 BOM 先剥离）后交给现有 `json.NewDecoder`（`UseNumber()`）。
  - 限制：回写仍是标准 JSON（`json.MarshalIndent`），原注释会丢失。缓解措施：写前备份完整保留原文件（已有 `.agenthub-backups` 或 P5 收口后的配置备份），返回结果附带 warning `config_comments_normalized` 提示「配置文件中的注释已在规范化写入时移除，原文已备份」。这在 99% 场景比「直接报解析错误拒绝安装」体验好且零风险。
- **高效进阶方案（第二步，可选）**：引入 `github.com/tailscale/hujson`（支持 JSONC AST 且能按原始字节区间替换局部值）。只把 `mcpServers.<serverName>` 对应的节点替换为新 JSON 字节，文件其余部分（注释、空行、缩进、键顺序）逐字节保留，彻底不丢注释。
  - 对比：需新增第三方依赖并过 `scripts/check-go-mod.sh`（`go mod verify`、`go mod tidy -diff`、供应链许可审查），改造 `configmerge.go` 所有 `map[string]any` 操作为 AST patch 成本约 1 天；适合对配置注释极度敏感的场景，可作为后续 enhancement。

#### （3）「装了但未生效」的治理检查与告警（`governance.go` / `postValidate`）

1. **MCP 遮蔽检查（`mcp_shadowed_<agent>`，只读检查）**：
   - 对 `config_merge` 活跃安装记录，检查是否存在更高优先级同名条目覆盖托管条目：
     - CodeBuddy：读 `~/.codebuddy.json` → `projects[canonicalProjectPath].mcpServers[server]` 是否存在（local 覆盖 project/user）；项目级还要检查用户级文件或项目高优先候选文件中是否因为「只读第一个文件」而根本没读托管写入的那个文件（例如托管写了旧 `mcp.json`，但 `.mcp.json` 也存在且不含该 server → 直接判为 `ok=false` 或强 warning，detail 指明 `effective_file` 路径）。这一条非常实用，能兜住任何候选优先级边界问题。
     - 通用做法：治理检查直接复用「目标平台有效配置文件解析函数 `effectiveConfigPath(agent, scope, projectPath)`」判断托管条目所在的 `cfgPath` 是否就是该作用域实际生效的文件。
2. **Trae 项目级 MCP 开关提示**：在 `asset install` 项目级 `config_merge` 结果 `warnings` 中固定追加提示 `trae_project_mcp_requires_manual_enable`（文案：「Trae 项目级 MCP 默认关闭，请在 设置 > MCP 中开启项目级 MCP 开关后生效」）。在尚未确认 Trae `settings.json` 开关的确切 JSON 键名之前，**不猜键名、不代写开关**，避免破坏客户端设置；后续实机抓到确切键名后再纳入 `governance` 自动检测。
3. **Trae 技能禁用检查**：项目级技能安装后若 `<project>/.trae/skill-config.json` 存在，读取禁用列表（先实机生成一次确认 JSON 结构再写解析，未确认前仅检查文件存在并提示），命中时输出 warning。
4. **刷新机制结论与文档化**（区分事实与待实测项）：
   - **CodeBuddy**：官方文档确认支持配置变更监听以更新命令列表，但 MCP server 进程重连在故障排除章节仍建议「重启 WorkBuddy Code 应用」；技能优先级 `project > user > plugin` 同名覆盖，项目技能放进 `.codebuddy/skills` 新开会话即被发现（已开长会话是否立即重扫技能列表需实测）。
   - **WorkBuddy**：官方文档支持用户级/项目级 `mcp.json`，UI 内配置集成；外部改文件后建议新开会话验证，必要时在「插件 → MCP 服务器」里查看连接状态或重载。
   - **DSH**：技能 `watch: true` 默认热监听（见 §4，已证实）；MCP 走 bundle 重载插件生效。

### 3.3 实机验证计划（沙箱隔离，不污染真实全局配置）

1. 在工作区建临时沙箱目录 `D:/files/AIWorkSpace/WorkBuddy/develop-space/agenthub/.tmp-e2e-sandbox/`（不入库，加入 `.gitignore` 检查确认）。
2. 通过 `AGENTHUB_<PLATFORM>_HOME_OVERRIDE` 指向沙箱 HOME 跑文件落点与合并断言（这部分进 CI 自动化测试，覆盖全部新路径候选规则：仅存在废弃文件、仅存在推荐文件、两者并存、全不存在）。
3. 真实客户端核验（对 CodeBuddy CLI 可全自动）：
   - 在项目级沙箱目录放测试 MCP（如 `npx -y @modelcontextprotocol/server-everything` 或本地 node 最小 stdio server，避免 npx 网络超时优先用本地 node 脚本）写入 `.mcp.json`；
   - 运行 `codebuddy mcp list` 与 `codebuddy -p --settings '{"enabledMcpjsonServers":["agenthub-probe"]}' "..."` 验证 `project` 作用域读取与审批参数行为；
   - 测试 JSONC 注释文件被 AgentHub 合并后，`codebuddy mcp list` 仍能正常解析。
4. WorkBuddy / Trae CN 桌面端：给出 3 步人工核验清单（检查 `mcp.json` 是否出现在「MCP 服务器」列表 → 开关启用状态 → 发一句触发技能/MCP 的对话验证工具名出现）。未执行人工核验前，在手册中如实标注「自动核验范围与待人工确认项」。

---

## 4. P1：DSH 适配深化——从 probe-only 到 Skill 支持，MCP 走 bundle

### 4.1 本轮源码级调研结论（证据充分，无需再等用户手动开客户端查格式）

证据来源：本机安装包 `D:/Environment/DSH NEXT/resources/app.asar`（2026-12-31 构建）内的 `@deepseek-ai` 官方源码与内置 `dsh-doc` 参考文档（只读提取，未改动任何文件）。

#### （A）DSH 支持文件式技能，且默认热加载

来自 `node_modules/@deepseek-ai/dsh-skill-filesystem/lib/index.js`：

- 默认扫描根目录（`includeDefaultRoots: true`）：
  - 项目根：`<projectRoot>/.dsh/skills` 与 `<projectRoot>/.agents/skills`；
  - 用户根：`join(this.dshHome, "skills")`（默认 `~/.dsh/skills`，**排除 `.system` 子目录**）与 `join(this.agentsHome, "skills")`（`~/.agents/skills`）；
  - 另支持 `customSkillDirs` 配置自定义目录。
- 目录约定：`<root>/<skill-name>/SKILL.md`（匹配 `segments.length === 2 && segments[1] === "SKILL.md"`），同时兼容 `<root>/<name>.md` 单文件形式；frontmatter 用 `yaml.parse` 解析。
- **刷新机制（已证实）**：配置默认 `watch: true`、`watchStabilityThresholdMs: 200`、`watchPollIntervalMs: 100`，使用 chokidar 监听上述根目录，精确匹配 `SKILL.md` 与单层 `.md` 文件的新增/修改/删除事件（排除目录增删事件 `addDir/unlinkDir` 触发重扫），通过 `canonicalizeWatchPath` 归一化路径并处理大小写/真实路径。
- 结论：**DSH Skill 完全可以走标准 `file_tree` 安装**，写到 `~/.dsh/skills/<id>/SKILL.md`（全局）或 `<project>/.dsh/skills/<id>/SKILL.md`（项目级）即可被 DSH 自动发现并热加载。

#### （B）DSH 的 MCP 不是 `mcp.json`，而是 Cordis bundle

来自 `dsh-agent-preset/skills/dsh-doc/references/mcp-bundle.md` 与 `configuration.md`：

- DSH 接入 MCP 的标准方式是创建 **configuration-only bundle**：
  - 目录含 `package.json`（manifest 声明唯一 `name`、`version`、`dsh.bundle.patch` 指向 patch 文件，无 Host/Client 入口文件）和 `cordis.patch.yml`（插入已内置安装的 `@deepseek-ai/dsh-mcp-client` 行，配置 `serverName`、`transport: stdio | streamable-http`、`command`/`args`/`env`/`cwd` 或 `url`，以及 `failOnStartupError`）；
  - 然后通过 DSH 的 `plugin_manager` 工具安装/启用/修复/卸载该 bundle 到当前 profile（`~/.dsh/profiles/desktop/package.json` 的 `dsh.profile.bundles` 列表中可见当前启用的 bundle）。
- 官方明确约束（`configuration.md` 原文要点）：**永远不要通过读取、过滤、重写 profile 的 `cordis.patch.yml` 来持久化配置**——该文件属于用户，含其它插件的 insert、注释与 `!!js` 表达式；插件改配置须用 `ctx.get('configEditor').edit(entry, ...)`（它串行化写盘、保留其余内容、并拒绝更高层覆盖的值）。
- 结论：**不能把 DSH MCP 硬塞进现有 `config_merge`**。贸然改 `cordis.patch.yml` 或伪造 `mcp.json` 都会与 Cordis Loader 插件模型冲突。

### 4.2 分阶段落地方案

#### 阶段 1（常规稳妥，推荐立即实施，0.5–1 天）：DSH Skill `file_tree` 接入

- 修改 `specs.go` 中 `dsh`：
  - `ProbeOnly: false`（去掉 probe-only 限制），`ProbeDirs` 移除或保留作为探测补充；
  - `UserSkillDirs: []string{".dsh/skills"}`，`ProjectSkillDir: ".dsh/skills"`（不默认写 `.agents/skills`，因为 `.agents/skills` 是多 Agent 共享目录，容易产生跨平台同名覆盖；在 `env inspect` 中可标注共享目录存在）；
  - `ConfigFormat: ""`、`ConfigSection: ""`（DSH 不支持 `config_merge`，保持空声明）。
- 行为边界：
  - `asset install` / `asset update`（placement=`file_tree`，skill/workflow 资源文件）正常安装到 DSH 技能目录，复用全部 staging/journal/边车/回滚能力；
  - 对 placement=`config_merge` 或 kind 为 MCP 配置的资产请求 `--target dsh`：在 Plan 阶段明确拒绝，返回 `ENV_UNAVAILABLE`（或按现有 placement 不支持错误码），message 写明 `dsh MCP is managed via Cordis bundles, not a JSON/TOML config file; bundle placement is not implemented yet`；
  - 平台自动探测优先级：DSH 排在末位（保持 `workbuddy > trae-cn > trae > codebuddy > codex > dsh`），避免装错目标。
- 测试调整：
  - `agent_test.go`、`agents_test.go` 中原「DSH 拒绝安装」断言改为：「DSH skill 安装/卸载成功」「DSH config_merge 明确拒绝且错误信息含 bundle 提示」「DSH 探测不再标 `probe_only=true`（detected 后 capabilities 含 skill file_tree，不含 config_merge）」。
  - `governance.go` 的 `agent_env_<id>` 对 DSH 的 `p.ProbeOnly` 分支自然不再触发；本机未运行 DSH 客户端但 `~/.dsh` 存在且非 probe-only 时 `Detected` 判定逻辑检查 `Detect()`（确保 DSH 的 `Detected=true` 条件不依赖 Executable `--version` 成功——之前 `~/.dsh` 是靠 ProbeDirs 分支才标 `Detected` 的，去掉 `ProbeOnly` 后要在 `Detect` 中对 `ProbeDirs` 存在的场景同样允许 `Detected=true`，否则治理会误报 `agent_env_dsh: not detected`！这是改动时必须处理的一个隐藏耦合点）。

#### 阶段 2（高效进阶，独立排期，3–4 天）：DSH MCP `bundle` placement

不塞进 `config_merge`，新增第三种 placement `bundle`（或在 DSH 适配器内做 placement 映射，避免扩大 DB CHECK 枚举——DB `installations.placement` 当前有 `CHECK (placement IN ('file_tree','config_merge'))`，加新枚举值需迁移重建表！）。**权衡后给出两个子选项**：
  - **子选项 2a（推荐，零 DB 枚举迁移）**：在 AgentHub 内部用独立操作器 `DshBundleOperator` 实现安装/卸载/回滚，DB 中 placement 复用或新增枚举前先做迁移评估；若不希望改表，可将 bundle 目录落盘本身视为 `file_tree`（写到 `<dataDir>/bundles/<asset-id>/`），挂载动作作为安装后置步骤登记到 profile。但「挂载到 `profiles/desktop/package.json` 的 `bundles` 数组」本身是一次结构化配置写入，不应绕过安全校验。
  - 推荐的安全落地步骤（不直接手改 `cordis.patch.yml`）：
    1. 生成 configuration-only bundle 目录（`package.json` + `cordis.patch.yml` + `locale`/说明文件）放在 AgentHub 工作区管理的 `bundles/dsh/<asset-id>/<version>/` 下（纳入安装事务 staging 与备份）；
    2. 调用 DSH 官方安装通道：先调研本机 `dsh-mcp-manager` / `plugin_manager` 是否有 headless CLI 或本地 HTTP/RPC 接口（DSH desktop 配置 `port` 默认 `0` 动态端口，运行实例端口可从 `~/.dsh/logs/active-run.json` 或 logs 读取——**仅在 DSH 正在运行时可用**）；若无稳定 headless 接口，则更新 `~/.dsh/profiles/desktop/package.json` 的 `dsh.profile.bundles` 数组（保留其余字段、备份原文件、走 config_merge 同等级的事务与校验），触发 profile 重载或提示重启 DSH。
    3. `config` 中的 `command/args/env` 继续只写引用（`${VAR}`）不展开环境变量，凭证不落 bundle 明文。
  - 阶段 2 实施前，先确认「通过改 profile `package.json` bundles 添加本地路径 bundle 后 DSH 是否会自动 pnpm install 并挂载」这一运行时行为，用最小 demo MCP（如内置 ping）实测验证，再正式编码。

---

## 5. P1：备份轮转覆盖不全、配置目录污染与边车冲突

### 5.1 现状与额外发现

对照 `retention.go`（`PruneBackups`）与 ODR-007 / 06 §11 契约：

1. **轮转只覆盖一种目录**：`PruneBackups` 只清理 `<backups>/` 下非 `installations` 的子目录（`<backups>/<opID>/`）。以下备份产物**无限增长、永不清理**：
   - `<configDir>/.agenthub-backups/<opID>.<json|toml>`（`configmerge.go:183` 与 `:649` 写入）：每次 config install/update 都生成一份；
   - `<dbDir>/agenthub-backup-*.db`（`migrations.go:115`）：每次 schema 迁移生成一份；
   - `<dbPath>.pre-restore-<ts>`（`restore.go:48`）：每次 `workspace restore` 生成一份当前库安全副本；
   - `<backups>/installations/<instID>.json` 镜像：只按 `instID` 写单个文件，更新同 instID 时覆盖，既无历史版本镜像，也无孤儿镜像清理。
2. **未实现 ODR-007 / 06 §11 的保护与记账要求**：
   - 无 `protect_globs` 支持（`config.go` 的 `Security` 结构体只有 `protect_modified_files`、`backup_max_count`、`backup_max_bytes`）；
   - 未保护「可作为回滚目标的历史快照引用的备份」（只保护了当前 `installation_files.backup_ref` 和未结束 operation）；
   - 清理时未写 `audit_events`（06 §11 明文要求「清理行为写入 audit_events」）；
   - `installation info` 未按 06 §8 标注快照「可回滚/不可回滚」。
3. **新发现：配置备份散落污染目录 + 敏感信息扩散风险**：
   - 项目级 `config_merge` 会在**项目根目录**（或 `.trae/` 等配置所在目录）生成 `.agenthub-backups/` 隐藏目录。若项目纳入 Git 管理而用户未配 `.gitignore`，这些包含**其它 MCP Server 环境变量/令牌**的配置快照极易被误提交到公开仓库；
   - 若项目目录位于网盘同步目录（如坚果云、OneDrive），备份会连同敏感 env 一起被同步上云。
4. **新发现：config_merge 边车文件多资产互相覆盖**：
   - `configmerge.go` 提交时调用 `writeSidecar(filepath.Dir(cfgPath), sidecar)`，边车文件名固定为 `<dir>/.agenthub-installation.json`。
   - 当资产 A（server `foo`）和资产 B（server `bar`）都合并到同一个 `~/.workbuddy/mcp.json` 时，两者边车写到**同一个文件路径**，B 覆盖 A；卸载 A 时按边车判断归属也会拿错记录。

### 5.2 解决方案（方案 A：分类收口 + 引用保护 + 配额与审计，推荐）

1. **统一备份目录布局（新备份不再写到目标配置目录）**
   在 `<backups>/`（`cfg.ResolvedPaths().Backups`）下分三类目录，互不混算：
   - `<backups>/ops/<opID>/`：文件树覆盖/删除前旧文件备份（兼容旧路径 `<backups>/<opID>/` 只读与清理）；
   - `<backups>/config/<opID>.<ext>`：`config_merge` 写入前的完整配置备份（新位置；读取/回滚时先查新位置，不存在再回查 `<configDir>/.agenthub-backups/<opID>.<ext>` 兼容存量安装）；
   - `<backups>/db/`：迁移备份 `agenthub-backup-<ts>.db`（新迁移写入此处，读取时兼容 `<dbDir>` 同级旧文件）与 `restore` 前安全副本 `pre-restore-<ts>.db`。
   - 对存量 `.agenthub-backups/` 目录：提供一次性温和迁移（仅对未活跃引用且确认已写入新索引的文件移动到 `<backups>/config/` 并更新记录；保守做法是**只停止新增写入 + 把旧目录纳入只读清理扫描**，用户可手动删旧目录，避免跨卷移动风险）。
2. **config_merge 边车按 server 唯一命名，或归入 workspace**
   - 推荐：config_merge 的边车文件名改为 `.agenthub-mcp-<casefold(server)>.json`（仍放配置同目录便于客户端旁定位，或放 `<backups>/sidecars/` 下彻底不污染目标目录——但 06 §12 边车的价值在于目标侧可发现性，因此折中：文件名加 `server` 后缀保持唯一，权限正常写 `0o444` 但重写前先 `Chmod`）。
   - 同步修订 06 §12 契约说明：`config_merge` 边车按 `<server>` 维度命名，避免同配置文件多 server 覆盖。
3. **保护集合计算（删除前一次算全，避免边删边查）**
   - `protectedOps`：
     - 所有 `status NOT IN ('committed','failed','rolled_back','cancelled')` 的 operation ID；
     - 活跃（`installed/updating/removing/recovery_required`）与最近可回滚快照对应的 `installation_files.backup_ref` 引用的路径/目录；
     - 问题 P1 方案 A 中的不可变快照索引：对每个「仍在可回滚窗口内（受 `max_count` 约束的前 N 个有效快照）」的快照，保护其内容兜底所需的备份引用（若回滚内容主要来自 Git commit / CAS，则快照清单本身不受 `PruneBackups` 删除，仅当它指向的 `backups/<opID>` 被删且 Git 对象不可用时才从 `available` 列表移除）。
   - 配额规则：
     - 文件树与 config 备份合计受 `backup_max_count`（默认 10）与 `backup_max_bytes`（默认 2GiB）约束（或按类分别计 `max_count`，建议合计计 `max_bytes`、各自最多保留 `max_count` 组 op，语义清晰）；
     - DB 迁移备份与 `pre-restore` 备份独立设上限：`db_backup_keep` 默认 5 份、`pre_restore_keep` 默认 3 份（配置项可选，不配就用默认值），避免 DB 备份挤占文件回滚名额；
     - `security.backup_protect_globs`（新增 `yaml:"backup_protect_globs"`）按相对 `<backups>` 的 slash 路径用 `path.Match` 匹配，命中即永久保护（用户显式保护优先于一切配额）；
     - 至少保留每类最新 1 份未保护项；若全部剩余项均被保护导致仍超 `max_bytes`，停止删除并返回 warning `backup_budget_exceeded_by_protection`，绝不删受保护项。
4. **审计与可回滚标注**
   - 每删除一个备份项，向 `audit_events` 插入一条记录（类型 `backup_pruned`，记录 `path`、`size`、`reason`（`over_count`/`over_bytes`/`orphan`）、关联 `operation_id`、`ts`）。
   - 清理孤儿项：不在 `operations` 表中也未被引用的 `<backups>/<opID>` 旧目录，若 `ModTime` 超过 24 小时且无未完成 operation 关联，作为 `orphan` 清理（防止中途崩溃残留目录永久占空间）。
   - `installation info` / `asset rollback` dry-run 输出 `snapshots: [{op_id, version, committed_at, rollback_available, reason}]`，与真实回滚寻址共用同一个 `ResolveRollbackSnapshot()` 函数——**界面说可回滚的，执行就一定能回滚**，从机制上消除口径不一致。

### 5.3 对照方案 B（进阶：CAS 去重 + 单一层级预算）

如果 P1 回滚直接上方案 B（CAS 内容寻址），则不再需要按 op 目录保存重复文件副本：
- 增量备份只存「被替换/删除文件的旧哈希」，内容写入 `<backups>/cas/`；
- 轮转只需按快照 manifest 的引用关系做 mark-sweep 回收 CAS 中无引用的 blob，再控制快照保留窗口 `max_count`；
- 优点是备份体积最小（多个版本未改文件零重复占用）、天然支持按内容寻址清理；缺点是必须先完成 CAS 存储层改造。
- **推荐**：先落地方案 A 解决「散落目录污染、敏感备份不清理、无保护无审计」的现实风险；CAS 留作后续演进。

---

## 6. P2：设计包 v0.2.0 与实现漂移同步方案

### 6.1 差异清单（需要回写的具体章节）

代码已演进但 `D:/Downloads/AgentHub-PRD-and-Detailed-Design-v0.2.0/agenthub-design-pack` 未同步的点：

| 设计文件 | 当前文档描述 | 代码实际行为（含本方案落地后目标态） | 回写内容 |
|---|---|---|---|
| `PRD.md` / `README.md` | 以 Codex 为主要适配对象，版本 `0.2.0` | 多平台控制平面：WorkBuddy、Trae（CN/国际）、CodeBuddy、Codex、DSH；CLI 版本 `0.1.0` | 目标环境更新为国内主流 Agent 平台矩阵；版本与修订说明 |
| `02-domain-model.md` | 枚举与状态定义 | `placement` 已含 `config_merge`；`operations.operation_type` 含 `config_write` 与 `workflow_run`（迁移 v2 重建表） | 核对并同步 `domain/enums.go` 与 `migrations.go` 当前 CHECK 约束列表 |
| `06-asset-lifecycle-and-installer.md` | 安装器生命周期主要围绕 file_tree | 新增 `config_merge` 分支（`config_write`、托管键 command/args/env、写前完整文件备份、`RollbackConfig`、按托管键哈希做漂移检查）；回滚复用快照引擎（本方案 P1）；跨进程 OS 锁（本方案 P2）；备份目录分类与配额（P5）；config_merge 边车命名（P5） | 补 config_merge 事务与回滚子节、锁载体实现映射（`lockfile` 包）、备份目录布局与 `protect_globs` 字段、边车命名规则 |
| `07-agent-adapter-and-integrations.md` | Codex 适配为主；项目级路径标注「约定，待实测确认」 | 已有 5→6 个 Spec（增 `trae-cn`）与能力矩阵；CodeBuddy 多级候选路径与审批/遮蔽规则、Trae 项目级 MCP 开关与 `skill-config.json`、DSH skill 文件式根目录与 `watch` 热加载、DSH MCP bundle 方向 | 重写 §平台矩阵与路径表，标注「官方文档已核实 / 本机已核实 / 待实机确认」三级证据状态（不再用笼统“待实测”） |
| `08-cli-specification.md` | 命令签名早期版本 | 已有 `asset sync`（真实同步别名）、`workspace restore --from`、`workflow list/info/run`（`--authorize --digest` 单次授权 + `EXECUTE_AUTH_REQUIRED`）、`asset rollback` 的 config_merge 分流与真实快照寻址、`env list/inspect/doctor` 写 `environments` 表、`--target` 自动探测规则、错误码/警告码补充说明 | 更新命令表、flag 说明、退出码（含 workflow executor 缺失返回 `ENV_UNAVAILABLE` exit 7、锁冲突返回 `TARGET_FILE_LOCKED`） |
| `09-storage-and-database.md` | schema v1 基线 | 当前迁移已到 v3：`asset_versions.eol_policy`（v3）、`operations` 含 `workflow_run`（v2）、`environments` 表用途、`input_snapshot` 在 `config_write` 中保存 `from_version/to_version/backup/write_mode` | 补迁移版本史表与各版本 DDL 变更摘要 |
| `10-security-and-governance.md` | 原治理检查清单 | 已实现 `config_schema` 真校验、`source_path_*`、`identity_conflict`、`project_declaration_*`、`backup_size`、`agent_env_<id>`；`file_drift` 对 `config_entry` 按托管键规范化 JSON 哈希比较；本方案新增 `mcp_shadowed_<agent>` / `write_locks` | 更新 §10 §7 检查项表格，附每项检查条件与误报防护说明 |
| `12-open-decisions-and-adr.md` | ODR-004「路径不冻结，契约冻结」 | ODR-007 补充 config/db 备份细则；新增 ADR-012（建议编号，写入时核对现有最大 ADR 号）：DSH Skill 采用 `~/.dsh/skills` 文件式约定，DSH MCP 不采用配置文件合并而采用 Cordis configuration-only bundle；记录 CodeBuddy `.mcp.json` 只读首个存在文件与 JSONC 规范化策略决策 | 追加 ADR 与 ODR 补遗，保持原 ODR-001~008 历史结论不篡改（用追加注记方式） |
| `11-mvp-plan-and-acceptance.md` | 必测故障注入清单（含并发锁） | 本方案 P1/P2 落地后并发锁、回滚快照寻址测试真正闭环 | 在追溯矩阵勾选对应测试文件/用例名 |

### 6.2 落点与防错流程

- **另存新版本目录，不原地覆盖 v0.2.0**：将 `D:/Downloads/AgentHub-PRD-and-Detailed-Design-v0.2.0` 复制为 `D:/Downloads/AgentHub-PRD-and-Detailed-Design-v0.2.1/`（保留 v0.2.0 作为交叉评审通过时的历史基线快照；v0.1.0 同理已保留）。`document-pack.json` 中 `version` 改为 `"0.2.1"`，`revision_note` 写明本次同步的实现行为清单。
- **同步仓库内文档**：`agenthub/README.md`（平台支持矩阵、已知限制更新：去掉「DSH 仅探测」、更新 CodeBuddy/Trae-CN 注意事项）、`agenthub/CHANGELOG.md`（在 `0.1.0` 或新增 `0.1.1` 段落记录修复）、`agenthub/docs/manual.md`（同步实际命令行为、DSH 技能用法、Trae 项目级 MCP 手动开关步骤、CodeBuddy 项目 MCP 审批提示）。
- **一致性自动核对**：写一个小校验脚本（临时运行，不入库或放 `scripts/check-design-docs.mjs`）检查：
  1. `document-pack.json.files` 列出的每个文件都存在，且目录中无漏列的 `.md`；
  2. 文档中出现的平台 ID 集合与 `internal/adapters/agent/specs.go` 的 `Spec.ID` 一致；
  3. 文档中引用的 `placement` / `operation_type` 枚举与 `migrations.go` 最新 CHECK 一致；
  4. 文档内相对 Markdown 链接均可解析。

---

## 7. P2（工具链与知识资产治理）：Archify 升级、深度诊断与 UFG 落点

本组事项均涉及用户环境或外部知识库写入，**按规则需用户明确确认后再执行**，此处给出具体可执行步骤与推荐选项。

### 7.1 Archify 升级：`3.3.5` → `3.5.0`

- **已核实的官方稳定版元数据**（只读拉取 `https://archify.si/skill-updates/archify/stable.json`）：
  - `version`: `3.5.0`，发布时间 `2026-12-27T16:08:23Z`，仓库 `https://github.com/tt-a1i/archify` tag `v3.5.0`；
  - 官方声明 `artifact.sha256`: `beaf5f36a6d929fcc8bde223c71ead1480236e4d7345e633d905bf366fa7d1cc`（下载页/包格式需以 Release 附件实际对应哈希为准，若下载到的 zip 哈希与该 manifest 哈希算法对象不同，以 Release 页公布的 sha256 为准并核对来源域名）；
  - 更新摘要：Macro-Grid 与 Workflow 工艺改进、零依赖 MCP server、browser core、PR Artifacts V1、单屏 Viewer 直接保存 HTML、Node Inspector；
  - Release Notes：`https://github.com/tt-a1i/archify/releases/tag/v3.5.0`。
- **官方规则约束**：Archify 的 `references/update-awareness.md` 明确规定工作流自身绝不下载/安装更新，必须由用户明确同意后协助安装。
- **升级步骤（安全可回滚）**：
  1. 下载 GitHub Release `v3.5.0` 对应 skill 发布包到临时目录并校验 SHA-256；同时读取 Release 页确认升级说明中的 breaking changes（重点确认 3.3.5 → 3.5.0 的 candidate JSON schema 是否向后兼容）。
  2. 完整备份当前技能目录 `C:/Users/12412/.workbuddy/skills/archify` 到同级临时备份目录（如 `archify-backup-3.3.5-<ts>`，验证备份完整后再动原目录）。
  3. 解压替换 `archify` 目录内容（保留目录路径不变），运行 `node bin/archify.mjs --help` 确认 CLI 可执行。
  4. **兼容性验证（不覆盖现有 HTML）**：对 `.archify/` 下现有的三份 `candidate.json` 用新版本跑 `validate` 和 `finalize` 输出到新目录（加 `--out-dir review-3.5.0`），确认四道门禁（validate / deliver / strict check / browser-check）全过；若旧 candidate 因 schema 变更校验失败，按 3.5.0 的 `migrate` 命令或 schema 迁移字段后再生成。
  5. 若验证失败且无法快速修复：用备份目录完整还原 `archify`（回滚至 3.3.5），并记录原因。
  6. **联动规则（用户硬规则）**：升级属于「改动 skill」，收尾前必须执行 `skill-flowmap`：在项目根（或包含 `.workbuddy/skills` 的对应根目录，先确认 `build.py --help` 支持的用户级目录参数）运行 `python C:/Users/12412/.workbuddy/skills/skill-flowmap/scripts/build.py --if-changed`，报告输出结果，未经确认不改 `scenarios.yaml` 归属。

### 7.2 Architecture Diagnosis（代码架构深度诊断）

- 本机 `archify.mjs --help` 已确认存在 `code-analysis prepare` / `check` / `serve` 子命令；3.3.5 的 Architecture Diagnosis offer 同样要求先征得用户同意。
- 建议顺序：**先完成 Archify 升级到 3.5.0，再跑 Diagnosis**，避免刚生成的分析结果立即过时。
- 具体执行（在 AgentHub 仓库根）：
  ```bash
  node <archify路径>/bin/archify.mjs code-analysis prepare D:/files/AIWorkSpace/WorkBuddy/develop-space/agenthub --language go --out <repo>/../.archify/code-analysis-<ts>
  ```
  随后按其产出的 `check` 指令运行诊断检查。
- 预期关注点（结合本次人工代码阅读预判，最终以工具报告为准）：
  - 超大文件与职责膨胀：`internal/application/install/configmerge.go`（约 890 行，集解析、合并、安装、更新、卸载、回滚于一体）与 `lifecycle_ops.go` / `ops.go`；
  - 模块依赖方向：`application/install` 直接依赖 `adapters/agent`（当前通过 `specForAgent` 取 MCP 格式），确认是否符合设计中的分层约束；
  - 循环依赖、包耦合度与错误码使用一致性。
- 报告仅作为整改输入，**不把低风险风格告警当阻塞项**；确认的高价值问题（如超大文件拆分、跨层依赖）再单独立项。

### 7.3 三张架构图目视复核

- 现状：`.archify/` 下三张 HTML（`architecture-agenthub-20270101-231200/agenthub-architecture.html`、`sequence-agenthub-install-20270101-231200/agenthub-install-sequence.html`、`workflow-agenthub-usage-20270101-231200/agenthub-usage-flow.html`）均只通过了自动门禁，**未做人工目视复核**；且图基于 `f8f0d9c` 代码证据，当前 HEAD 已到 `cb63306`（新增了 MCP 回滚、环境快照、workflow 预检等）。
- 建议步骤：
  1. 先决定是否要把图中内容更新到最新代码（如 `sequence` 图补 pre-check / 锁步骤可在 P2 落地后一并更新，避免画两次）；
  2. 用浏览器/预览逐张打开 HTML，切换深浅色主题，检查节点重叠、连线交叉、中文截断、缩放可读性与代码证据链接跳转；
  3. 发现问题只改 `candidate.json` 对应局部并重跑 `finalize`（带 `--out-dir review-<n>`）；
  4. 未做目视复核前，对外描述统一保持「自动检查已通过；未做人工目视复核」，不虚报质量状态。

### 7.4 使用手册与三张 HTML 的 UFG 治理落点建议

以下为**推荐方案对比**，最终执行前必须加载 `universal-file-governance` skill 按其现查序号与落点（**不能直接沿用此前预估的 `K349` 序号**，若期间被其它文件占用会撞号）。

| 对象 | 推荐选项 | 落点方向 | 理由与优缺点 |
|---|---|---|---|
| `agenthub/docs/manual.md` 使用手册 | **推荐：A**（也可选择 B） | **A**：知识库 `01_Knowledge/K_技术/`（治理命名 `YYYYMMDD-K<实查序号>-AgentHub 使用手册-FINAL-v1.0.md`） | A 优点：作为个人可检索的长期工具手册沉淀，支持后续检索与 ima 关联；缺点：与仓库内 `docs/manual.md` 形成两份副本，后续更新需以仓库版为源再同步。B：不入库只随 Git 仓库管理——零冗余，但脱离 Obsidian/ima 检索体系 |
| 三张 HTML 架构图 | **推荐：A（与手册同库归档）** | **A**：`01_Knowledge/K_技术/`（与手册同主题命名，如 `...-AgentHub 架构图/时序图/使用流程图`） | HTML 在 UFG 默认规则中易被误判到 `03_Tools/T_脚本`，但它们本质是**架构说明文档而非工具脚本**。A 让图与手册聚合，知识检索体验最好；备选 B：入 `04_Documents/D_方案/`（若用户把架构设计图定位为项目方案交付物而非长期知识卡片则选 B）；不推荐落 `03_Tools` |

- 若手册与 HTML 都入库，HTML 引用方式需确认（UFG 规则下 HTML 作为独立治理条目分别登记台账，还是在库内以相对链接互链），执行时严格按 skill 的入库/附件规则操作，不手工拼路径写入。

---

## 8. 实施路线建议（供确认排期）

按「先修正确性与安全底座，再修平台适配事实，最后同步设计包与归档」的顺序，建议拆成以下可独立提交、独立过 CI 的批次：

1. **批次 1（平台事实快修 + DSH Skill）**：P3 的 CodeBuddy `.mcp.json` 候选与项目级路径修正、Trae CN 拆分（`trae-cn`）、JSONC 状态机解析、DSH Skill `file_tree`（含 `Detect()` 耦合点修复）+ 对应单测/e2e。
   - 理由：改动面集中在 `specs.go`/`agent.go`/`configmerge.go`，用户可立即装对目录；不等大重构即可发布 `v0.1.1`（或下一 tag）。
2. **批次 2（回滚与边车正确性）**：P1 方案 A（不可变快照清单 + Git blob 读取 + 复用 Update 执行引擎 + 回滚后保持 active Installation）+ `writeSidecar` 只读覆盖修复 + config_merge 边车唯一命名。
3. **批次 3（并发锁）**：P2 `lockfile` 包 + 接入 install/update/uninstall/rollback/config_merge/recover/source sync + doctor/governance `write_locks` + 并发 kill 测试。
4. **批次 4（备份收口与保留策略）**：P5 分类目录 + 引用保护 + `backup_protect_globs` + `audit_events` + `installation info` 可回滚标注（与批次 2 的快照索引对接）。
5. **批次 5（文档与外部资产，可并行穿插）**：P6 设计包 `v0.2.1`（在批次 1–4 合入后一次性写准）+ `README`/`CHANGELOG`/`manual.md` 更新；P7 经用户确认后执行 Archify 升级、Diagnosis、目视复核与 UFG 归档。
6. **可选批次 6（进阶）**：DSH MCP bundle placement（P4 阶段 2）、JSONC AST 保注释局部写（`hujson`）、CAS 内容寻址回滚（P1 方案 B）。

每个批次完成的统一门禁：`go test ./... -count=1` 全绿、`bash scripts/check-go-mod.sh` 通过、推送 `gitee` 与 `github` 双端 `main` 并确认 GitHub Actions `CI` 为 `success`（避免再次出现两端 SHA 分叉）。

---

## 9. 实施结果（2027-01-02，批次 1–5 已落地）

| 批次 | 对应问题 | 提交 | 结果 |
|---|---|---|---|
| 批次 1 | P3 平台适配修正 + P4 阶段 1（DSH 技能） | `210a65f` | 已完成：`trae-cn` 拆分、CodeBuddy 多候选路径（用户级 `.codebuddy/.mcp.json` 优先；项目级 `.mcp.json` 优先）与 JSONC 词法状态机解析、DSH 技能 `file_tree` 接入（MCP 明确拒绝并提示 bundle）、`mcp_shadowed_<asset>` 治理检查 |
| 批次 2 | P1 回滚重构 + 边车修复 | `0e23b33` | 已完成：不可变快照清单 `backups/snapshots/<opID>.json`、Git 版本 worktree 物化、复用 Update 引擎、回滚后保持 `installed`、`--confirm` 漂移确认、`RollbackConfig` 保持 active、边车只读属性修复、config_merge 边车按 server 唯一命名 |
| 批次 3 | P2 跨进程写锁 | `2d01c7f` | 已完成：`internal/infrastructure/lockfile`（Windows `LockFileEx` 高偏移单字节锁 / Unix `flock`）、接入 install/update/uninstall/rollback/config_merge/recover/source sync、锁冲突 `TARGET_FILE_LOCKED`、`write_locks` 治理报告、强杀释放单测 |
| 批次 4 | P5 备份收口与轮转保护 | `d52f326` | 已完成：`ops/config/db` 分类布局、`backup_protect_globs`、`backup_db_keep`/`backup_pre_restore_keep`、清理写 `audit_events`、`installation info` 快照可回滚标注、`backup_budget_exceeded` 审计 |
| 批次 5 | P6 设计包与仓库文档 | `cb0b587` | 已完成：设计包另存 `AgentHub-PRD-and-Detailed-Design-v0.2.1`（v0.2.0 基线不变，8 篇文档追加实现同步附录、`document-pack.json` 升 0.2.1）；`README.md`、`CHANGELOG.md`（0.1.1 段）、`docs/manual.md` 同步 |

门禁结果：`bash scripts/check-go-mod.sh` 全项通过；`go test ./... -count=1` 全部包通过（cli 约 202s）；`bin/agenthub.exe` 已重建；Gitee 与 GitHub `main` 已推送同一提交。

### 未在本轮执行（需确认或属可选进阶）

- **P7 外部工具链与归档**（需确认）：Archify `3.3.5 → 3.5.0` 升级（官方规则要求用户明确同意并用备份+哈希校验安装）、Architecture Diagnosis（`archify code-analysis prepare`）、三张 HTML 目视复核、手册与图的 UFG 入库落点（A/B/C 选项待拍板）。
- **可选批次 6（进阶）**：DSH MCP `bundle` placement（阶段 2）、JSONC AST 保留注释局部写（`hujson`）、CAS 内容寻址回滚（P1 方案 B）。
- **人工核验项**：Trae「项目级 MCP」开关的 `settings.json` 确切键名（未确认前只告警不代写）；各桌面客户端在新装/更新技能与 MCP 后是否需要重启/重载才识别。
