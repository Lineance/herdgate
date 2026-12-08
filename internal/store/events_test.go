package store

import (
	"testing"

	"github.com/Lineance/herdgate/internal/model"
)

func TestRingOrderAndCapacity(t *testing.T) {
	r := New(3)
	for _, res := range []string{"a", "b", "c", "d"} {
		r.Add(model.Event{Task: "t", Result: res})
	}
	evs := r.All()
	if len(evs) != 3 {
		t.Fatalf("len = %d, want 3", len(evs))
	}
	if evs[0].Result != "b" || evs[2].Result != "d" {
		t.Errorf("oldest overwritten: %+v", evs)
	}
}

func TestRingEmpty(t *testing.T) {
	r := New(5)
	if evs := r.All(); len(evs) != 0 {
		t.Errorf("empty ring should return no events, got %+v", evs)
	}
}

func TestRingNilSafe(t *testing.T) {
	var r *Ring
	r.Add(model.Event{Task: "t"}) // must not panic
	if evs := r.All(); len(evs) != 0 {
		t.Errorf("nil ring should return no events")
	}
}

func TestRingStampsTime(t *testing.T) {
	r := New(2)
	r.Add(model.Event{Task: "t", Result: "dispatched"})
	if r.All()[0].Time == "" {
		t.Error("Add should stamp the time")
	}
}

func TestRingSeedKeepsTimesAndOrder(t *testing.T) {
	r := New(3)
	r.Seed([]model.Event{
		{Time: "t1", Result: "a"},
		{Time: "t2", Result: "b"},
		{Time: "t3", Result: "c"},
		{Time: "t4", Result: "d"},
	})
	evs := r.All()
	if len(evs) != 3 || evs[0].Result != "b" || evs[2].Result != "d" {
		t.Fatalf("seed = %+v", evs)
	}
	if evs[0].Time != "t2" {
		t.Errorf("seed must keep stored times, got %q", evs[0].Time)
	}
}
