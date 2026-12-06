package schedule

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Lineance/herdgate/internal/model"
)

func TestReconcileTemplates(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "daily")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	tplDir := t.TempDir()
	tasks := []model.Task{{Name: "daily", Dir: dir}}

	// create task-local template → registered as task-daily.md
	if err := os.WriteFile(filepath.Join(dir, "template.md"),
		[]byte("---\nname: task-daily\ncommand: /usr/local/bin/pi-bolt\n---\nbody"), 0o644); err != nil {
		t.Fatal(err)
	}
	c, u, r, w, err := ReconcileTemplates(tasks, tplDir)
	if err != nil || len(w) != 0 {
		t.Fatalf("err=%v warnings=%v", err, w)
	}
	if len(c) != 1 || len(u) != 0 || len(r) != 0 {
		t.Fatalf("created/updated/removed = %v %v %v", c, u, r)
	}
	b, _ := os.ReadFile(filepath.Join(tplDir, "task-daily.md"))
	if !strings.Contains(string(b), "body") {
		t.Error("content mismatch")
	}

	// edit → updated
	if err := os.WriteFile(filepath.Join(dir, "template.md"),
		[]byte("---\nname: task-daily\ncommand: /usr/local/bin/pi-bolt\n---\nbody v2"), 0o644); err != nil {
		t.Fatal(err)
	}
	c, u, r, _, err = ReconcileTemplates(tasks, tplDir)
	if err != nil || len(c) != 0 || len(u) != 1 || len(r) != 0 {
		t.Fatalf("update: %v %v %v", c, u, r)
	}

	// task-local template removed → cleaned from tplDir
	if err := os.Remove(filepath.Join(dir, "template.md")); err != nil {
		t.Fatal(err)
	}
	c, u, r, _, err = ReconcileTemplates(tasks, tplDir)
	if err != nil || len(c) != 0 || len(u) != 0 || len(r) != 1 {
		t.Fatalf("remove: %v %v %v", c, u, r)
	}
	if _, err := os.Stat(filepath.Join(tplDir, "task-daily.md")); !os.IsNotExist(err) {
		t.Error("stale task template should be removed")
	}

	// non-task- prefixed templates (user-managed) untouched
	if err := os.WriteFile(filepath.Join(tplDir, "user-own.md"), []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, _, _, err = ReconcileTemplates(tasks, tplDir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(tplDir, "user-own.md")); err != nil {
		t.Error("user-managed template must not be touched")
	}
}
