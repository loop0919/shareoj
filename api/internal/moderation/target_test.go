package moderation

import "testing"

func TestParseTarget(t *testing.T) {
	const (
		site  = "https://www.share-oj.net"
		id    = "0b5f3c9e-2a41-4c1e-9d7a-6f0e8b2c4d11"
		other = "7c1d2e3f-4a5b-4c6d-8e7f-9a0b1c2d3e4f"
	)
	for _, c := range []struct{ raw, kind, value string }{
		{"alice", "handle", "alice"},
		{" Alice ", "handle", "alice"},
		{"@alice", "handle", "alice"},
		{site + "/users/alice", "handle", "alice"},
		{"/users/alice/", "handle", "alice"},
		{site + "/problems/" + id, "problem", id},
		{site + "/problems/" + id + "?x=1#y", "problem", id},
		{"https://example.com/blog/" + id, "post", id},
		{site + "/contests/" + id, "contest", id},
		{site + "/contests/" + id + "/a", "contest", id},
		{site + "/contests/" + id + "/problems/" + other, "problem", other},
	} {
		kind, value, ok := ParseTarget(c.raw)
		if !ok || kind != c.kind || value != c.value {
			t.Errorf("ParseTarget(%q) = %q, %q, %v, want %q, %q", c.raw, kind, value, ok, c.kind, c.value)
		}
	}
	// A submission's page, or a list of them, is under a problem or contest whose owner is not the submitter.
	for _, raw := range []string{"deleted_0123456789a", "", site + "/", "/problems/not-a-uuid", "a b",
		site + "/problems/" + id + "/submissions/" + other,
		site + "/problems/" + id + "/submissions",
		site + "/contests/" + id + "/submissions/" + other,
		site + "/contests/" + id + "/submissions?user=alice",
		site + "/contests/" + id + "/my-submissions/" + other,
		site + "/contests/" + id + "/my-submissions",
		site + "/contests/" + id + "/problems/" + other + "/submissions",
		site + "/my/submissions/" + other,
		site + "/submissions/" + other,
	} {
		if kind, value, ok := ParseTarget(raw); ok {
			t.Errorf("ParseTarget(%q) = %q, %q, want no target", raw, kind, value)
		}
	}
}
