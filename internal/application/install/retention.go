package install

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// PruneBackups 按 ODR-007 清理操作备份目录（backups/<opID>/）：
//   - 保留最近 backup_max_count 个；
//   - 总占用超过 backup_max_bytes 时从最旧开始继续删（至少保留最新 1 个）；
//   - 被 installation_files.backup_ref 引用、或对应 operation 未结束的备份不删除。
//
// 返回删除的目录数。迁移备份（agenthub-backup-*.db）与 installations/ 镜像不在此范围。
func (s *Service) PruneBackups() int {
	root := s.Cfg.ResolvedPaths().Backups
	ents, err := os.ReadDir(root)
	if err != nil {
		return 0
	}
	protected := map[string]bool{}
	if rows, qerr := s.DB.Query(`SELECT backup_ref FROM installation_files WHERE backup_ref IS NOT NULL AND backup_ref != ''`); qerr == nil {
		for rows.Next() {
			var ref string
			if rows.Scan(&ref) == nil {
				ref = filepath.ToSlash(ref)
				if strings.HasPrefix(ref, "backups/") {
					if op := strings.SplitN(strings.TrimPrefix(ref, "backups/"), "/", 2)[0]; op != "" {
						protected[op] = true
					}
				}
			}
		}
		rows.Close()
	}
	if rows, qerr := s.DB.Query(`SELECT id FROM operations WHERE status NOT IN ('committed','failed','rolled_back','cancelled')`); qerr == nil {
		for rows.Next() {
			var id string
			if rows.Scan(&id) == nil {
				protected[id] = true
			}
		}
		rows.Close()
	}

	type cand struct {
		name string
		path string
		size int64
		mod  time.Time
	}
	var dirs []cand
	for _, e := range ents {
		if !e.IsDir() || e.Name() == "installations" {
			continue
		}
		info, ierr := e.Info()
		if ierr != nil {
			continue
		}
		p := filepath.Join(root, e.Name())
		dirs = append(dirs, cand{e.Name(), p, pathSize(p), info.ModTime()})
	}
	sort.Slice(dirs, func(i, j int) bool { return dirs[i].mod.After(dirs[j].mod) })

	maxCount := s.Cfg.BackupMaxCount()
	maxBytes := s.Cfg.BackupMaxBytes()
	keep := map[string]bool{}
	total := int64(0)
	for i, d := range dirs {
		if protected[d.name] || i < maxCount {
			keep[d.name] = true
			total += d.size
		}
	}
	removed := 0
	// 超出字节上限：从最旧的未保护项开始删（保留最新 1 个）
	for i := len(dirs) - 1; i > 0 && total > maxBytes; i-- {
		d := dirs[i]
		if protected[d.name] || !keep[d.name] {
			continue
		}
		if os.RemoveAll(d.path) == nil {
			delete(keep, d.name)
			total -= d.size
			removed++
		}
	}
	for _, d := range dirs {
		if keep[d.name] {
			continue
		}
		if os.RemoveAll(d.path) == nil {
			removed++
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
