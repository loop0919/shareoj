package capacity

import (
	"strings"
	"testing"
	"time"
)

func TestAutoWindowCapsAtThreeHours(t *testing.T) {
	start := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	long := AutoWindow(start, start.Add(7*time.Hour))
	if !long.Opens.Equal(start.Add(-30*time.Minute)) || !long.Closes.Equal(start.Add(3*time.Hour+15*time.Minute)) {
		t.Fatal(long)
	}
	short := AutoWindow(start, start.Add(100*time.Minute))
	if !short.Closes.Equal(start.Add(115 * time.Minute)) {
		t.Fatal(short)
	}
}

func TestPlanWindowCoversTheWholeContest(t *testing.T) {
	start, end := time.Date(2026, 12, 29, 15, 0, 0, 0, time.UTC), time.Date(2027, 1, 2, 15, 0, 0, 0, time.UTC)
	w := PlanWindow(start, end)
	if !w.Opens.Equal(time.Date(2026, 12, 29, 14, 30, 0, 0, time.UTC)) || !w.Closes.Equal(time.Date(2027, 1, 2, 15, 15, 0, 0, time.UTC)) {
		t.Fatal(w)
	}
	if !w.Open(start) || w.Open(w.Closes) || w.Open(w.Opens.Add(-time.Second)) || !w.Open(w.Opens) {
		t.Fatal("Open must include Opens and exclude Closes")
	}
}

func TestAdmit(t *testing.T) {
	base := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	contest := func(h float64) Window {
		s := base.Add(time.Duration(h * float64(time.Hour)))
		return Window{Opens: s.Add(-30 * time.Minute), Closes: s.Add(3*time.Hour + 15*time.Minute)}
	}
	for _, tc := range []struct {
		name string
		in   []Window
		want []bool
	}{
		{"third within 24 hours", []Window{contest(-10), contest(-5), contest(0)}, []bool{true, true, false}},
		{"counts every admitted window", []Window{contest(-25), contest(-5), contest(0)}, []bool{true, true, false}},
		{"old windows are not counted", []Window{contest(-30), contest(0), {Opens: base.Add(-6 * time.Minute), Closes: base.Add(time.Hour)}}, []bool{true, true, true}},
	} {
		got := Admit(tc.in)
		for i := range tc.want {
			if got[i] != tc.want[i] {
				t.Fatalf("%s: %v, want %v", tc.name, got, tc.want)
			}
		}
	}
}

// @ADR-0052
func TestPlanTarget(t *testing.T) {
	start := time.Date(2026, 12, 29, 15, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		p          Plan
		now        time.Duration
		peak, want int
	}{
		{Plan{5, 0}, 2 * time.Hour, 0, 5},
		{Plan{5, 2}, -10 * time.Minute, 0, 5},
		{Plan{5, 2}, 29 * time.Minute, 0, 5},
		{Plan{5, 2}, 30 * time.Minute, 0, 2},
		{Plan{5, 2}, time.Hour, 2, 3},
		{Plan{5, 2}, time.Hour, 10, 5},
		{Plan{5, 2}, time.Hour, -1, 5},
	} {
		if got := tc.p.Target(start, start.Add(tc.now), tc.peak); got != tc.want {
			t.Errorf("%v at %v peak %d: %d, want %d", tc.p, tc.now, tc.peak, got, tc.want)
		}
	}
}

func TestPlanValid(t *testing.T) {
	for _, p := range []Plan{{1, 0}, {7, 0}, {5, 2}, {5, 5}} {
		if !p.Valid() {
			t.Errorf("%v must be valid", p)
		}
	}
	for _, p := range []Plan{{0, 0}, {8, 0}, {2, 5}, {5, 8}, {5, -1}} {
		if p.Valid() {
			t.Errorf("%v must be invalid", p)
		}
	}
}

func TestPlanString(t *testing.T) {
	if got := (Plan{5, 0}).String(); got != "5台で一定" {
		t.Fatal(got)
	}
	if got := (Plan{5, 2}).String(); got != "5台→最小2台" {
		t.Fatal(got)
	}
}

func TestParseContest(t *testing.T) {
	const id = "c0000000-0000-4000-8000-000000000001"
	const host = "https://www.share-oj.net"
	for _, raw := range []string{
		host + "/contests/" + id,
		host + "/contests/" + id + "/problems/c0000000-0000-4000-8000-000000000002",
		host + "/contests/" + strings.ToUpper(id) + "/standings?tab=1#top",
		id,
		"  " + id + "  ",
	} {
		if got, ok := ParseContest(raw); !ok || got != id {
			t.Errorf("%q: %q %v", raw, got, ok)
		}
	}
	for _, raw := range []string{host + "/problems/" + id, "alice", "", host + "/contests/not-a-uuid"} {
		if got, ok := ParseContest(raw); ok {
			t.Errorf("%q must be refused, got %q", raw, got)
		}
	}
}
