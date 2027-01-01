package install

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// PruneBackups 按 ODR-007 / 06 §11 清理备份（只删未被保护的项，每次删除写 audit_events）：
//
//	<backups>/ops/<opID>/ 与旧布局 <backups>/<opID>/   ：ops 类，保留最近 backup_max_count 个；
//	<backups>/config/<opID>.<ext>                       ：config 类，保留最近 backup_max_count 个；
//	ops + config 合计超过 backup_max_bytes 时从最旧未保护项开始删（每类至少保留最新 1 个）；
//	<backups>/db/agenthub-backup-*.db                   ：保留最近 backup_db_keep（默认 5）份；
//	<backups>/db/pre-restore-*.db                       ：保留最近 backup_pre_restore_keep（默认 3）份。
//
// 保护集合：未结束 Operation 的备份、被 installation_files.backup_ref 引用的备份、
// 命中 security.backup_protect_globs 的备份；受保护项永不删除。若只剩受保护项仍超预算，
// 记录 backup_budget_exceeded 审计事件并停止删除（不硬删保护项）。
// snapshots/、installations/ 不参与清理。
func (s *Service) PruneBackups() int {
	root := s.Cfg.ResolvedPaths().Backups
	ents, err := os.ReadDir(root)
	if err != nil {
		return 0
	}

	// 保护集合
	protectedOps := map[string]bool{}
	if rows, qerr := s.DB.Query(`SELECT backup_ref FROM installation_files WHERE backup_ref IS NOT NULL AND backup_ref != ''`); qerr == nil {
		for rows.Next() {
			var ref string
			if rows.Scan(&ref) == nil {
				if op := opIDFromBackupRef(ref); op != "" {
					protectedOps[op] = true
				}
			}
		}
		rows.Close()
	}
	if rows, qerr := s.DB.Query(`SELECT id FROM operations WHERE status NOT IN ('committed','failed','rolled_back','cancelled')`); qerr == nil {
		for rows.Next() {
			var id string
			if rows.Scan(&id) == nil {
				protectedOps[id] = true
			}
		}
		rows.Close()
	}
	globs := s.Cfg.Security.BackupProtectGlobs

	type entry struct {
		key       string // 唯一键：category + ":" + name
		category  string // ops | config
		opID      string
		path      string
		rel       string // 相对 backups 根的 slash 路径（审计与 glob 用）
		globRels  []string
		size      int64
		mod       time.Time
		protected bool
	}
	var entries []entry
	// ops：新布局 ops/*（目录）；旧布局 <root>/*（目录，排除保留目录名）
	reserved := map[string]bool{"ops": true, "config": true, "db": true, "snapshots": true, "installations": true}
	if sub, serr := os.ReadDir(filepath.Join(root, "ops")); serr == nil {
		for _, e := range sub {
			if !e.IsDir() {
				continue
			}
			info, ierr := e.Info()
			if ierr != nil {
				continue
			}
			p := filepath.Join(root, "ops", e.Name())
			entries = append(entries, entry{
				key: "ops:" + e.Name(), category: "ops", opID: e.Name(), path: p,
				rel: "ops/" + e.Name(), globRels: []string{"ops/" + e.Name(), e.Name()},
				size: pathSize(p), mod: info.ModTime(),
				protected: protectedOps[e.Name()] || matchesProtectGlobs(globs, "ops/"+e.Name(), e.Name()),
			})
		}
	}
	for _, e := range ents {
		if !e.IsDir() || reserved[e.Name()] {
			continue
		}
		info, ierr := e.Info()
		if ierr != nil {
			continue
		}
		p := filepath.Join(root, e.Name())
		entries = append(entries, entry{
			key: "ops:" + e.Name(), category: "ops", opID: e.Name(), path: p,
			rel: e.Name(), globRels: []string{e.Name(), "ops/" + e.Name()},
			size: pathSize(p), mod: info.ModTime(),
			protected: protectedOps[e.Name()] || matchesProtectGlobs(globs, e.Name(), "ops/"+e.Name()),
		})
	}
	// config：<root>/config/*（文件）
	if sub, serr := os.ReadDir(filepath.Join(root, "config")); serr == nil {
		for _, e := range sub {
			if e.IsDir() {
				continue
			}
			info, ierr := e.Info()
			if ierr != nil {
				continue
			}
			name := e.Name()
			base := name
			if i := strings.Index(base, "."); i >= 0 {
				base = base[:i]
			}
			entries = append(entries, entry{
				key: "config:" + name, category: "config", opID: base, path: filepath.Join(root, "config", name),
				rel: "config/" + name, globRels: []string{"config/" + name},
				size: info.Size(), mod: info.ModTime(),
				protected: protectedOps[base] || matchesProtectGlobs(globs, "config/"+name),
			})
		}
	}

	maxCount := s.Cfg.BackupMaxCount()
	maxBytes := s.Cfg.BackupMaxBytes()
	removed := 0
	// 各类别内按修改时间倒序（新→旧）
	sort.Slice(entries, func(i, j int) bool {
		if !entries[i].mod.Equal(entries[j].mod) {
			return entries[i].mod.After(entries[j].mod)
		}
		return entries[i].key < entries[j].key
	})
	keep := map[string]bool{}
	catIdx := map[string]int{}
	total := int64(0)
	for i := range entries {
		e := &entries[i]
		idx := catIdx[e.category]
		catIdx[e.category] = idx + 1
		if e.protected || idx < maxCount {
			keep[e.key] = true
			total += e.size
		}
	}
	// 删除超出数量的未保护项
	for i := range entries {
		e := &entries[i]
		if keep[e.key] {
			continue
		}
		if os.RemoveAll(e.path) == nil {
			removed++
			s.recordAudit("backup_pruned", e.opID, map[string]any{
				"path": e.rel, "category": e.category, "size": e.size, "reason": "over_count",
			})
		}
	}
	// 超出字节上限：从最旧未保护项开始删（每类至少保留最新 1 个）
	kept := make([]*entry, 0)
	for i := range entries {
		if keep[entries[i].key] {
			kept = append(kept, &entries[i])
		}
	}
	// kept 顺序为 新→旧；每类最新 1 个始终保留
	newestKeys := map[string]bool{}
	seenCat := map[string]bool{}
	for _, e := range kept {
		if !seenCat[e.category] {
			seenCat[e.category] = true
			newestKeys[e.key] = true
		}
	}
	for i := len(kept) - 1; i >= 0 && total > maxBytes; i-- {
		e := kept[i]
		if e.protected || newestKeys[e.key] {
			continue
		}
		if os.RemoveAll(e.path) == nil {
			delete(keep, e.key)
			total -= e.size
			removed++
			s.recordAudit("backup_pruned", e.opID, map[string]any{
				"path": e.rel, "category": e.category, "size": e.size, "reason": "over_bytes",
			})
		}
	}
	if total > maxBytes {
		s.recordAudit("backup_budget_exceeded", "", map[string]any{
			"total_bytes": total, "limit_bytes": maxBytes, "reason": "remaining items are protected or newest",
		})
	}

	// DB 目录：迁移备份与 pre-restore 副本按各自份数保留（不参与文件备份配额）
	dbDir := filepath.Join(root, "db")
	removed += s.pruneDBDir(dbDir, "agenthub-backup-*.db", s.Cfg.BackupDBKeep(), "db_backup")
	removed += s.pruneDBDir(dbDir, "pre-restore-*.db", s.Cfg.BackupPreRestoreKeep(), "pre_restore")
	return removed
}

// pruneDBDir 按通配保留最近 keep 份文件，其余删除并记审计。
func (s *Service) pruneDBDir(dir, pattern string, keep int, kind string) int {
	if keep < 1 {
		keep = 1
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	type fi struct {
		name string
		mod  time.Time
		size int64
	}
	var files []fi
	for _, e := range ents {
		if e.IsDir() {
			continue
		}
		ok, merr := filepath.Match(pattern, e.Name())
		if merr != nil || !ok {
			continue
		}
		info, ierr := e.Info()
		if ierr != nil {
			continue
		}
		files = append(files, fi{e.Name(), info.ModTime(), info.Size()})
	}
	sort.Slice(files, func(i, j int) bool {
		if !files[i].mod.Equal(files[j].mod) {
			return files[i].mod.After(files[j].mod)
		}
		return files[i].name > files[j].name
	})
	removed := 0
	for i := keep; i < len(files); i++ {
		if os.Remove(filepath.Join(dir, files[i].name)) == nil {
			removed++
			s.recordAudit("backup_pruned", "", map[string]any{
				"path": "db/" + files[i].name, "category": kind, "size": files[i].size, "reason": "db_over_count",
			})
		}
	}
	return removed
}

func pathSize(root string) int64 {
	var total int64
	_ = filepath.Walk(root, func(_ string, info os.FileInfo, err error) error {
		if err == nil && info != nil && !info.IsDir() {
			total += info.Size()
		}
		return nil
	})
	return total
}
