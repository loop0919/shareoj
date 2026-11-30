package moderation

import (
	"net/url"
	"regexp"
	"slices"
	"strings"

	"judge/api/internal/profiles"
)

var (
	// handlePattern is the rule of user_profiles.handle.
	handlePattern = regexp.MustCompile(`^[a-z][a-z0-9_]{2,19}$`)
	idPattern     = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
)

// ParseTarget reads what an operator names: a handle, or the address of a user page, problem, post or contest. An
// address is read by its path alone, so a link copied from any host, or with a query or a fragment, names the same
// target. A contest's problem page names the problem, and any other page under a contest names the contest.
// A deleted account's placeholder names nobody, since it is no handle anyone chose. Nor does the page of a submission
// or of a list of them, whose submitters are not the owner of the problem or contest it is under.
func ParseTarget(raw string) (kind, value string, ok bool) {
	raw = strings.TrimSpace(raw)
	if !strings.Contains(raw, "/") {
		name := strings.ToLower(strings.TrimPrefix(raw, "@"))
		if !validHandle(name) {
			return "", "", false
		}
		return "handle", name, true
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", "", false
	}
	parts := strings.FieldsFunc(strings.ToLower(u.Path), func(r rune) bool { return r == '/' })
	if len(parts) < 2 || slices.ContainsFunc(parts, func(p string) bool { return p == "submissions" || p == "my-submissions" }) {
		return "", "", false
	}
	switch {
	case parts[0] == "users" && validHandle(parts[1]):
		return "handle", parts[1], true
	case parts[0] == "problems" && idPattern.MatchString(parts[1]):
		return "problem", parts[1], true
	case parts[0] == "blog" && idPattern.MatchString(parts[1]):
		return "post", parts[1], true
	case parts[0] == "contests" && idPattern.MatchString(parts[1]):
		if len(parts) >= 4 && parts[2] == "problems" && idPattern.MatchString(parts[3]) {
			return "problem", parts[3], true
		}
		return "contest", parts[1], true
	}
	return "", "", false
}

func validHandle(name string) bool {
	return handlePattern.MatchString(name) && !profiles.DeletedHandle.MatchString(name)
}
