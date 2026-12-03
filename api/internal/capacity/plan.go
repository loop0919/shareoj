// Package capacity holds the pure rules that size the judge pool for a contest: when hosts are wanted, which windows
// fit the daily budget, how many hosts a plan wants at a moment, and how an operator names a contest.
package capacity

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"
)

const (
	// Lead and Tail are how long before the start and after the end hosts are wanted.
	Lead = 30 * time.Minute
	Tail = 15 * time.Minute
	// AutoSpan caps the automatic window to the first hours, when submissions peak.
	AutoSpan = 3 * time.Hour
	// Budget is the total length of automatic windows admitted within 24 hours.
	Budget = 8 * time.Hour
	// Ramp is how long a plan holds its starting count after the start.
	Ramp = 30 * time.Minute
	// Lookback is how far back the peak load is taken.
	Lookback = 30 * time.Minute
	// MaxHosts counts every host that can judge, the primary included.
	MaxHosts = 7
)

// Defaults used only when judge_pool_status has no value; they match the infra/judge defaults.
const (
	DefaultMinParticipants = 5
	DefaultHosts           = 3
)

var idPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// Window is the span in which hosts are wanted.
type Window struct{ Opens, Closes time.Time }

// Open reports whether the window is open at the given time.
func (w Window) Open(at time.Time) bool { return !w.Opens.After(at) && w.Closes.After(at) }

// AutoWindow is the window of a contest without a plan: the first AutoSpan of it.
func AutoWindow(start, end time.Time) Window {
	if limit := start.Add(AutoSpan); end.After(limit) {
		end = limit
	}
	return Window{Opens: start.Add(-Lead), Closes: end.Add(Tail)}
}

// PlanWindow is the window of a contest with a plan: all of it.
func PlanWindow(start, end time.Time) Window {
	return Window{Opens: start.Add(-Lead), Closes: end.Add(Tail)}
}

// Admit takes windows in opening order and reports which fit Budget within 24 hours.
func Admit(windows []Window) []bool {
	ok := make([]bool, len(windows))
	var admitted []Window
	for i, w := range windows {
		used := w.Closes.Sub(w.Opens)
		for _, a := range admitted {
			if a.Closes.After(w.Opens.Add(-24 * time.Hour)) {
				used += a.Closes.Sub(a.Opens)
			}
		}
		if used > Budget {
			continue
		}
		ok[i] = true
		admitted = append(admitted, w)
	}
	return ok
}

// Plan sizes a contest: Max hosts at first, then down to Min as the load allows. Min == 0 keeps Max throughout.
type Plan struct{ Max, Min int }

// Valid reports whether the plan is within 1..MaxHosts and Min is 0 or at most Max.
func (p Plan) Valid() bool {
	return p.Max >= 1 && p.Max <= MaxHosts && p.Min >= 0 && p.Min <= p.Max
}

// Target is the number of hosts wanted at now. peak is the largest recent load, or negative when unknown.
func (p Plan) Target(start, now time.Time, peak int) int {
	if p.Min == 0 || peak < 0 || now.Before(start.Add(Ramp)) {
		return p.Max
	}
	return min(max(peak+1, p.Min), p.Max)
}

func (p Plan) String() string {
	if p.Min == 0 {
		return fmt.Sprintf("%d台で一定", p.Max)
	}
	return fmt.Sprintf("%d台→最小%d台", p.Max, p.Min)
}

// ParseContest reads the contest an operator names: an address under /contests/, or a bare id. An address is read by
// its path alone, so a query or a fragment does not matter.
func ParseContest(raw string) (id string, ok bool) {
	raw = strings.TrimSpace(raw)
	if !strings.Contains(raw, "/") {
		id = strings.ToLower(raw)
		return id, idPattern.MatchString(id)
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", false
	}
	parts := strings.FieldsFunc(strings.ToLower(u.Path), func(r rune) bool { return r == '/' })
	if len(parts) >= 2 && parts[0] == "contests" && idPattern.MatchString(parts[1]) {
		return parts[1], true
	}
	return "", false
}
