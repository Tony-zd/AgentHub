package cli

import (
	"database/sql"
	"os"
	"strings"
	"testing"

	_ "modernc.org/sqlite"
)

func setOperationStatus(t *testing.T, dbPath, opID, status string) error {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+dbPath)
	if err != nil {
		return err
	}
	defer db.Close()
	_, err = db.Exec(`UPDATE operations SET status=? WHERE id=?`, status, opID)
	return err
}

// truncateJournalTo 把 journal 截断到最后一条 state_after 等于 targetState 的记录（模拟崩溃）。
func truncateJournalTo(t *testing.T, path, targetState string) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read journal: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	var out []string
	for _, line := range lines {
		out = append(out, line)
		if strings.Contains(line, `"state_after":"`+targetState+`"`) {
			break
		}
	}
	if err := os.WriteFile(path, []byte(strings.Join(out, "\n")+"\n"), 0o644); err != nil {
		t.Fatalf("write journal: %v", err)
	}
}

func deleteInstallation(t *testing.T, dbPath string) error {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+dbPath)
	if err != nil {
		return err
	}
	defer db.Close()
	_, err = db.Exec(`DELETE FROM installations`)
	return err
}
