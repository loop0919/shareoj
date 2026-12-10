package testdb

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestURLReturnsTheServer(t *testing.T) {
	t.Setenv("TEST_DATABASE_URL", "postgresql://example")
	if got := URL(t); got != "postgresql://example" {
		t.Fatalf("URL() = %q", got)
	}
}

// The skip and the failure end the test, so each runs in a child process of this test binary.
func TestURLWithoutTheServer(t *testing.T) {
	if mode := os.Getenv("TESTDB_CHILD"); mode != "" {
		URL(t)
		t.Fatal("URL returned without a server")
	}
	for _, c := range []struct {
		name, require, want string
		fails               bool
	}{
		{"skips by default", "", "--- SKIP", false},
		{"fails when required", "1", "--- FAIL", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			cmd := exec.Command(os.Args[0], "-test.run", "^TestURLWithoutTheServer$", "-test.v")
			cmd.Env = append(os.Environ(), "TESTDB_CHILD=1", "TEST_DATABASE_URL=", "REQUIRE_TEST_DATABASE="+c.require)
			out, err := cmd.CombinedOutput()
			if (err != nil) != c.fails {
				t.Fatalf("exit error %v, want failure %v:\n%s", err, c.fails, out)
			}
			if !strings.Contains(string(out), c.want) {
				t.Fatalf("output lacks %q:\n%s", c.want, out)
			}
		})
	}
}
