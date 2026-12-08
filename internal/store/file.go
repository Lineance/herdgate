package store

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Lineance/herdgate/internal/model"
)

// Log persists events as JSONL, one file per local day
// (events-2006-01-02.jsonl). Append-only and mutex-serialized; no fsync, so
// a crash may lose trailing lines, an accepted trade-off (spec §7).
type Log struct {
	dir string
	mu  sync.Mutex
	day string
	f   *os.File
}

// NewLog returns a log writing under dir (created on first append). An empty
// dir disables persistence: every method is a no-op.
func NewLog(dir string) *Log { return &Log{dir: dir} }

// Append writes one event, rotating the daily file when the date changes.
func (l *Log) Append(e model.Event) error {
	if l == nil || l.dir == "" {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := l.roll(time.Now().Format("2006-01-02")); err != nil {
		return err
	}
	b, err := json.Marshal(e)
	if err != nil {
		return err
	}
	_, err = l.f.Write(append(b, '\n'))
	return err
}

// roll points the log at day's file, creating the dir and the file as
// needed; caller holds the mutex. Only the date string is compared: if the
// state dir is deleted externally the handle keeps writing to the
// unlinked inode and events are silently lost — accepted roughness, the
// dir is ours (spec §7).
func (l *Log) roll(day string) error {
	if l.f != nil && l.day == day {
		return nil
	}
	if l.f != nil {
		_ = l.f.Close()
		l.f = nil
	}
	if err := os.MkdirAll(l.dir, 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(l.dir, "events-"+day+".jsonl"),
		os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	l.f, l.day = f, day
	return nil
}

// Tail returns the last n events of today's file, oldest first; a missing
// or unreadable file yields nil. Used to hydrate the dashboard ring on
// startup; corrupt lines are skipped.
func (l *Log) Tail(n int) []model.Event {
	if l == nil || l.dir == "" {
		return nil
	}
	day := time.Now().Format("2006-01-02")
	b, err := os.ReadFile(filepath.Join(l.dir, "events-"+day+".jsonl"))
	if err != nil {
		return nil
	}
	var out []model.Event
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		if line == "" {
			continue
		}
		var e model.Event
		if json.Unmarshal([]byte(line), &e) == nil {
			out = append(out, e)
		}
	}
	if len(out) > n {
		out = out[len(out)-n:]
	}
	return out
}
