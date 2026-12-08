package notify

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRunCapturesOutputAndEnv(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "chan.sh")
	script := "#!/bin/bash\nprintf '%s|%s|%s' \"$HERD_CHANNEL\" \"$HERD_TASK\" \"$(cat)\"\n"
	if err := os.WriteFile(p, []byte(script), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := Run(p, "telegram", "daily", "hello")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if out != "telegram|daily|hello" {
		t.Errorf("out = %q", out)
	}
}

func TestRunNonZeroExitIsError(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "chan.sh")
	if err := os.WriteFile(p, []byte("#!/bin/bash\necho boom >&2\nexit 3\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := Run(p, "c", "t", "x")
	if err == nil {
		t.Fatal("non-zero exit must error")
	}
	if !strings.Contains(out, "boom") {
		t.Errorf("stderr should be captured in detail, got %q", out)
	}
}

func TestRunMissingScript(t *testing.T) {
	if _, err := Run(filepath.Join(t.TempDir(), "ghost.sh"), "c", "t", "x"); err == nil {
		t.Error("missing script must error")
	}
}
