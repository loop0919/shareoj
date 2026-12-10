package main

import (
	"bytes"
	"context"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// testdata/contract/help.txt is what the commands print about themselves: the usage line, each command's options and
// what an unknown command answers. Scripts and agents read these, so a change shows up as a diff in the pull request.
// Rewrite it on purpose with go test -run HelpContract -update
var updateContract = flag.Bool("update", false, "rewrite testdata/contract/help.txt")

func TestHelpContract(t *testing.T) {
	t.Setenv("SHAREOJ_API_URL", "")
	invocations := [][]string{{}, {"help"}, {"guide", "--help"}, {"completions"}, {"no-such-command"}}
	for _, c := range commands {
		if c.args >= 0 {
			invocations = append(invocations, []string{c.name, "--help"})
		}
	}
	var out strings.Builder
	for _, args := range invocations {
		var printed bytes.Buffer
		err := run(context.Background(), args, &printed)
		out.WriteString("$ shareoj " + strings.Join(args, " ") + "\n")
		out.WriteString(printed.String())
		if err != nil {
			out.WriteString("error: " + err.Error() + "\n")
		}
		out.WriteString("\n")
	}
	got := []byte(out.String())

	path := filepath.Join("testdata", "contract", "help.txt")
	if *updateContract {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v; write it with go test -run HelpContract -update", err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("%s changed. If the change is meant, rewrite it with go test -run HelpContract -update\n--- want\n%s\n--- got\n%s", path, want, got)
	}
}
