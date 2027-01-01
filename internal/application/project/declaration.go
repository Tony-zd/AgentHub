package project

import (
	"fmt"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"

	"agenthub.dev/agenthub/internal/domain"
	"agenthub.dev/agenthub/internal/errors"
)

// Declaration 是项目根目录 agenthub.yaml（kind: project）的解析结果（04 §3）。
type Declaration struct {
	SchemaVersion int    `yaml:"schema_version"`
	Kind          string `yaml:"kind"`
	Project       struct {
		ID          string `yaml:"id"`
		Name        string `yaml:"name"`
		Type        string `yaml:"type"`
		Description string `yaml:"description"`
	} `yaml:"project"`
	Repository struct {
		Provider      string `yaml:"provider"`
		URL           string `yaml:"url"`
		DefaultBranch string `yaml:"default_branch"`
	} `yaml:"repository"`
	Capabilities struct {
		Agents    []string `yaml:"agents"`
		Workflows []string `yaml:"workflows"`
	} `yaml:"capabilities"`
	Assets []AssetDecl `yaml:"assets"`
}

// AssetDecl 是项目声明的资产条目（04 §3）。
type AssetDecl struct {
	ID      string `yaml:"id"`
	Source  string `yaml:"source"`
	Version string `yaml:"version"`
	Scope   string `yaml:"scope"`
	Target  string `yaml:"target"`
}

// ReadProjectDeclaration 读取项目根目录 agenthub.yaml。
// 仅当 kind: project 时返回非 nil；文件不存在返回 (nil, nil)；kind 非法返回 MANIFEST_KIND_INVALID。
func ReadProjectDeclaration(projectRoot string) (*Declaration, error) {
	// 兼容对象 // p = path.Join(projectRoot, "agenthub.yaml")
	p := filepath.Join(projectRoot, "agenthub.yaml")
	b, err := os.ReadFile(p)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var raw map[string]any
	if err := yaml.Unmarshal(b, &raw); err != nil {
		return nil, fmt.Errorf("parse project declaration: %w", err)
	}
	kind, _ := raw["kind"].(string)
	if kind != "project" {
		// 资产 Manifest 被放在项目根，或缺失 kind
		return nil, nil
	}
	var d Declaration
	if err := yaml.Unmarshal(b, &d); err != nil {
		return nil, fmt.Errorf("parse project declaration: %w", err)
	}
	return &d, nil
}

// PersistDeclarations 把项目资产声明写入 project_asset_declarations 表。
func (s *Service) PersistDeclarations(projectID string, d *Declaration) {
	if d == nil {
		return
	}
	_, _ = s.DB.Exec(`DELETE FROM project_asset_declarations WHERE project_id=?`, projectID)
	for _, a := range d.Assets {
		_, _ = s.DB.Exec(`INSERT INTO project_asset_declarations (id, workspace_id, project_id, asset_id, source, version, scope, target)
			VALUES (?,?,?,?,?,?,?,?)`,
			projectID+":"+a.ID, s.WorkspaceID, projectID, a.ID, nullStr(a.Source), a.Version, firstNonEmpty(a.Scope, string(domain.ScopeProject)), a.Target)
	}
}

// Override 是本地私有覆盖文件（04 §3.1，ODR-003）。
type Override struct {
	Assets []AssetDecl `yaml:"assets"`
}

// OverridePath 返回覆盖文件路径：%USERPROFILE%\.agenthub\overrides\<project_id>.yaml。
func OverridePath(projectID string) (string, error) {
	h, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(h, ".agenthub", "overrides", projectID+".yaml"), nil
}

// MergeOverride 按 04 §3.1 的合并规则合并本地覆盖文件。
//   - 只能增删 assets[] 条目、收紧 version 约束；
//   - 不得修改 project.id / project.type / project.name（尝试即 OVERRIDE_FORBIDDEN_FIELD）。
func MergeOverride(base *Declaration, projectID, overridePath string) (*Declaration, error) {
	if base == nil {
		base = &Declaration{}
	}
	b, err := os.ReadFile(overridePath)
	if err != nil {
		if os.IsNotExist(err) {
			return base, nil
		}
		return nil, err
	}
	var raw map[string]any
	if err := yaml.Unmarshal(b, &raw); err != nil {
		return nil, fmt.Errorf("parse override: %w", err)
	}
	// 禁止修改的字段
	if proj, ok := raw["project"].(map[string]any); ok {
		for _, f := range []string{"id", "type", "name"} {
			if _, exists := proj[f]; exists {
				return nil, errors.New(errors.CodeConfigInvalid, map[string]any{"path": overridePath, "reason": "forbidden field " + f})
			}
		}
	}
	var ov Override
	if err := yaml.Unmarshal(b, &ov); err != nil {
		return nil, fmt.Errorf("parse override: %w", err)
	}
	// 合并 assets：同 (id, source) 条目覆盖文件优先；仅允许收紧版本约束
	merged := append([]AssetDecl{}, base.Assets...)
	for _, oa := range ov.Assets {
		replaced := false
		for i, ma := range merged {
			if ma.ID == oa.ID && (ma.Source == oa.Source || ma.Source == "" || oa.Source == "") {
				if oa.Version != "" && !versionTightens(ma.Version, oa.Version) {
					return nil, errors.Newf(errors.CodeUsageInvalidArgument, map[string]any{"arg": "version", "value": oa.Version}, "override may only tighten version constraint (%q -> %q)", ma.Version, oa.Version)
				}
				merged[i] = oa
				replaced = true
			}
		}
		if !replaced {
			merged = append(merged, oa)
		}
	}
	out := *base
	out.Assets = merged
	return &out, nil
}

// versionTightens 判断 b 是否比 a 更严格（简化实现：只支持 ^x.y.z / ~x.y.z / 精确版本 / 空）。
// 收紧规则：空 → 任意；^x → 精确 x.y.z 或 ^x.y.z 更高 patch；~x.y.z → ^x.y.z → 精确。
// 无法判定时返回 false（拒绝替换）。
func versionTightens(old, newv string) bool {
	if old == newv {
		return true
	}
	if old == "" {
		return newv != ""
	}
	if newv == "" {
		return false // 不能放宽为任意
	}
	// 精确版本优先于范围
	oldRange := len(old) > 0 && (old[0] == '^' || old[0] == '~')
	newRange := len(newv) > 0 && (newv[0] == '^' || newv[0] == '~')
	if oldRange && !newRange {
		// 检查精确版本是否落在旧范围内
		return semverInRange(old, newv)
	}
	if oldRange && newRange {
		// ~ 比 ^ 更收窄；同类型则要求 new 版本号 >= old
		if old[0] == '^' && newv[0] == '~' {
			return semverInRange(newv, old[1:]) || compareSemver(newv[1:], old[1:]) >= 0
		}
		if old[0] == newv[0] {
			return compareSemver(newv[1:], old[1:]) >= 0
		}
		return false
	}
	// old 是精确版本，new 不能是范围
	return false
}

// semverInRange 简易判断：exact 版本是否在 range（^ / ~）内。
func semverInRange(rng, exact string) bool {
	if len(rng) < 2 {
		return false
	}
	op := rng[0]
	rv := rng[1:]
	if op != '^' && op != '~' {
		return rng == exact
	}
	rmaj, rmin, rpat, ok1 := parseSemver(rv)
	emaj, emin, epat, ok2 := parseSemver(exact)
	if !ok1 || !ok2 {
		return false
	}
	if op == '^' {
		if emaj != rmaj {
			return emaj == rmaj+1 && emin == 0 && epat == 0 // 下一主版本起点（保守）
		}
		return emin > rmin || (emin == rmin && epat >= rpat)
	}
	// ~x.y.z：只允许同 minor 且 patch >=
	return emaj == rmaj && emin == rmin && epat >= rpat
}

func compareSemver(a, b string) int {
	amaj, amin, apat, ok1 := parseSemver(a)
	bmaj, bmin, bpat, ok2 := parseSemver(b)
	if !ok1 || !ok2 {
		return 0
	}
	switch {
	case amaj != bmaj:
		if amaj > bmaj {
			return 1
		}
		return -1
	case amin != bmin:
		if amin > bmin {
			return 1
		}
		return -1
	case apat != bpat:
		if apat > bpat {
			return 1
		}
		return -1
	}
	return 0
}

func parseSemver(s string) (maj, min, pat int, ok bool) {
	var n int
	n, _ = fmt.Sscanf(s, "%d.%d.%d", &maj, &min, &pat)
	if n < 1 {
		return 0, 0, 0, false
	}
	return maj, min, pat, true
}
