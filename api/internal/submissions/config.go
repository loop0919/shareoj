package submissions

import (
	"slices"
	"strings"
)

type Config struct {
	JudgeImage           string
	JudgeRuntime         string
	JudgeEnabledRuntimes string
}

func (p Config) AvailableRuntimes() []Runtime {
	if p.Maintenance() {
		return []Runtime{}
	}
	if !strings.HasPrefix(p.JudgeImage, "sha256:") || len(p.JudgeImage) != 71 {
		return []Runtime{}
	}
	if p.JudgeRuntime == "cpp17-local" {
		return PublishedRuntimes("cpp17")
	}
	if p.local() {
		return PublishedRuntimes("cpp23-gcc,python314")
	}
	if p.JudgeRuntime != "cpp17-isolate" {
		return []Runtime{}
	}
	return PublishedRuntimes(p.JudgeEnabledRuntimes)
}

func (p Config) Maintenance() bool {
	return strings.TrimSpace(p.JudgeEnabledRuntimes) == "none"
}

func (p Config) Ready() error {
	if p.Maintenance() {
		return ErrMaintenance
	}
	if !strings.HasPrefix(p.JudgeImage, "sha256:") || len(p.JudgeImage) != 71 || (!p.local() && p.JudgeRuntime != "cpp17-isolate") {
		return ErrUnavailable
	}
	return nil
}

func (p Config) local() bool {
	return p.JudgeRuntime == "" || p.JudgeRuntime == "docker-local" || p.JudgeRuntime == "cpp17-local"
}

// SubmissionCatalog separates new submissions and code runs from runtimes retained
// for saved judge code and rejudging. Both versions must be enabled by the rollout.
func (p Config) SubmissionCatalog() (items, compatibility []Runtime) {
	items = p.AvailableRuntimes()
	const old = "kizu025"
	if !slices.ContainsFunc(items, func(rt Runtime) bool { return rt.ID == runtimeReplacements[old] }) {
		return items, nil
	}
	for i, rt := range items {
		if rt.ID == old {
			return slices.Delete(items, i, i+1), []Runtime{rt}
		}
	}
	return items, nil
}

func (p Config) submissionRuntimeIDs() []string {
	items, _ := p.SubmissionCatalog()
	return runtimeIDs(items)
}

func (p Config) RuntimeIDs() []string {
	return runtimeIDs(p.AvailableRuntimes())
}

func runtimeIDs(items []Runtime) []string {
	ids := make([]string, 0, len(items))
	for _, rt := range items {
		ids = append(ids, rt.ID)
	}
	return ids
}

// ContentRuntimeIDs is what saved judge code is checked against outside a submission. A judge rollout enables no
// runtime for a while, and that must not change saved state: a draft or the 定期便 preview and release.
func (p Config) ContentRuntimeIDs() []string {
	if p.Maintenance() {
		return RuntimeIDs()
	}
	return p.RuntimeIDs()
}

func RuntimeIDs() []string {
	return runtimeIDs(Runtimes)
}
