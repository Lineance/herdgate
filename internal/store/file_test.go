package store

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Lineance/herdgate/internal/model"
)

func TestLogAppendAndTail(t *testing.T) {
	dir := t.TempDir()
	l := NewLog(dir)
	for i, r := range []string{"a", "b"} {
		e := model.Event{Time: time.Now().Format("2006-01-02 15:04:05"), Task: "t", Source: "timer", Result: r, Detail: strconv.Itoa(i)}
		if err := l.Append(e); err != nil {
			t.Fatalf("Append: %v", err)
		}
	}
	day := time.Now().Format("2006-01-02")
	b, err := os.ReadFile(filepath.Join(dir, "events-"+day+".jsonl"))
	if err != nil {
		t.Fatalf("log file: %v", err)
	}
	if lines := strings.Split(strings.TrimSpace(string(b)), "\n"); len(lines) != 2 {
		t.Fatalf("lines = %d, want 2", len(lines))
	}
	evs := l.Tail(10)
	if len(evs) != 2 || evs[0].Result != "a" || evs[1].Result != "b" {
		t.Errorf("tail = %+v", evs)
	}
	if evs[0].Time == "" {
		t.Error("persisted event should keep its stamp")
	}
}

func TestLogDisabled(t *testing.T) {
	var nilLog *Log
	if err := nilLog.Append(model.Event{Task: "t"}); err != nil {
		t.Errorf("nil log must be a no-op: %v", err)
	}
	l := NewLog("")
	if err := l.Append(model.Event{Task: "t"}); err != nil {
		t.Errorf("empty dir must be a no-op: %v", err)
	}
	if evs := l.Tail(5); evs != nil {
		t.Errorf("disabled tail = %+v", evs)
	}
}

func TestLogRotation(t *testing.T) {
	dir := t.TempDir()
	l := NewLog(dir)
	if err := l.roll("2026-01-01"); err != nil {
		t.Fatalf("roll: %v", err)
	}
	if _, err := l.f.WriteString("{\"task\":\"a\"}\n"); err != nil {
		t.Fatal(err)
	}
	if err := l.roll("2026-01-02"); err != nil {
		t.Fatalf("roll: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "events-2026-01-01.jsonl")); err != nil {
		t.Errorf("day one file missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "events-2026-01-02.jsonl")); err != nil {
		t.Errorf("day two file missing: %v", err)
	}
}

func TestLogTailSkipsCorruptLines(t *testing.T) {
	dir := t.TempDir()
	day := time.Now().Format("2006-01-02")
	p := filepath.Join(dir, "events-"+day+".jsonl")
	if err := os.WriteFile(p, []byte("{\"task\":\"a\",\"result\":\"dispatched\"}\nnot-json\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	l := NewLog(dir)
	evs := l.Tail(10)
	if len(evs) != 1 || evs[0].Task != "a" {
		t.Errorf("tail = %+v, want one parsed event", evs)
	}
}
