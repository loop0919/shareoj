package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckWarnsAboutLowLimits(t *testing.T) {
	dir := example(t)
	// A non-sample case keeps check from warning about a test set of samples alone.
	write(t, filepath.Join(dir, "tests", "01.in"), "1\n")
	write(t, filepath.Join(dir, "tests", "01.out"), "1\n")
	config, err := os.ReadFile(filepath.Join(dir, "problem.toml"))
	if err != nil {
		t.Fatal(err)
	}
	check := func(time, memory string) (string, error) {
		text := strings.Replace(string(config), "time_limit_ms = 2000", "time_limit_ms = "+time, 1)
		text = strings.Replace(text, "memory_limit_mb = 512", "memory_limit_mb = "+memory, 1)
		write(t, filepath.Join(dir, "problem.toml"), text)
		var out strings.Builder
		err := run(context.Background(), []string{"check", dir}, &out)
		return out.String(), err
	}
	for _, tc := range []struct {
		time, memory string
		warns        bool
	}{{"2000", "512", false}, {"100", "64", false}, {"95", "512", true}, {"2000", "63", true}, {"5", "1", true}} {
		out, err := check(tc.time, tc.memory)
		if err != nil {
			t.Fatalf("%s ms, %s MiB: %v", tc.time, tc.memory, err)
		}
		if !strings.Contains(out, "OK:") {
			t.Fatalf("%s ms, %s MiB: not OK: %s", tc.time, tc.memory, out)
		}
		if tc.warns && (strings.Count(out, "warning:") != 1 || !strings.Contains(out, "warning: "+lowLimitWarning)) {
			t.Fatalf("%s ms, %s MiB: want one low-limit warning: %s", tc.time, tc.memory, out)
		}
		if !tc.warns && strings.Contains(out, "warning:") {
			t.Fatalf("%s ms, %s MiB: unexpected warning: %s", tc.time, tc.memory, out)
		}
	}
	if _, err := check("4", "512"); err == nil {
		t.Fatal("4 ms accepted")
	}
}
