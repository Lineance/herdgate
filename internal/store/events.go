// Package store holds the only in-memory state hub keeps: a bounded ring of
// recent dispatch events for the dashboard. Everything else is read live from
// the filesystem and herdr.
package store

import (
	"sync"
	"time"

	"github.com/Lineance/herdgate/internal/model"
)

// Ring is a fixed-capacity FIFO of events, safe for concurrent use.
// A nil *Ring or zero capacity makes Add a no-op.
type Ring struct {
	mu   sync.Mutex
	buf  []model.Event
	next int
	full bool
}

// New returns a ring with the given capacity.
func New(capacity int) *Ring {
	return &Ring{buf: make([]model.Event, capacity)}
}

// Add appends an event, stamping the time and overwriting the oldest entry
// once the ring is full.
func (r *Ring) Add(e model.Event) {
	if r == nil || len(r.buf) == 0 {
		return
	}
	e.Time = time.Now().Format("2006-01-02 15:04:05")
	r.mu.Lock()
	r.buf[r.next] = e
	r.next = (r.next + 1) % len(r.buf)
	if r.next == 0 {
		r.full = true
	}
	r.mu.Unlock()
}

// All returns buffered events, oldest first. Nil-safe.
func (r *Ring) All() []model.Event {
	if r == nil || len(r.buf) == 0 {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.full {
		return append([]model.Event(nil), r.buf[:r.next]...)
	}
	out := append([]model.Event(nil), r.buf[r.next:]...)
	return append(out, r.buf[:r.next]...)
}

// Seed pre-fills the ring with events (oldest first), keeping their stored
// timestamps. Used at startup to replay today's persisted log tail; events
// beyond capacity are dropped from the front.
func (r *Ring) Seed(evs []model.Event) {
	if r == nil || len(r.buf) == 0 {
		return
	}
	if len(evs) > len(r.buf) {
		evs = evs[len(evs)-len(r.buf):]
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, e := range evs {
		r.buf[r.next] = e
		r.next = (r.next + 1) % len(r.buf)
		if r.next == 0 {
			r.full = true
		}
	}
}
