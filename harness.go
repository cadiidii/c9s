package main

import (
	"errors"
	"fmt"
	"os/exec"
	"sort"
)

// ErrUnsupported is returned by a Harness for an operation it cannot provide
// (e.g. per-query cost for a harness that records no per-turn usage).
var ErrUnsupported = errors.New("not supported by this harness")

// Capabilities declares what a harness can do so the UI can degrade
// gracefully instead of showing empty or misleading data.
type Capabilities struct {
	HasCost    bool // session cost is recorded by the harness
	HasQueries bool // per-query breakdown is available
	CanDelete  bool // the session file can be deleted
	// DeleteNote, if set, is shown in the delete confirmation (e.g. when the
	// harness keeps its own index that c9s must not touch).
	DeleteNote string
}

// Harness abstracts one coding-agent's on-disk session storage and CLI so c9s
// can browse and launch sessions from Claude Code, pi, Codex, etc. uniformly.
type Harness interface {
	// Kind is the stable identifier used in config and the HARNESS column.
	Kind() string
	// Scan returns every project (sessions grouped by directory) for the context.
	Scan(ctx ContextConfig) ([]ProjectSummary, error)
	// Queries returns the per-query breakdown for one session file.
	Queries(path string) ([]QueryCost, error)
	// ResumeCmd builds the command that resumes sess.
	ResumeCmd(ctx ContextConfig, sess SessionSummary) (*exec.Cmd, error)
	// NewCmd builds the command that starts a new session in dir.
	NewCmd(ctx ContextConfig, dir string) (*exec.Cmd, error)
	Caps() Capabilities
}

var harnesses = map[string]Harness{}

func registerHarness(h Harness) { harnesses[h.Kind()] = h }

// DefaultHarness is used when a context does not declare one, so configs
// written before multi-harness support keep working.
const DefaultHarness = "claude"

// HarnessFor returns the harness for a context.
func HarnessFor(ctx ContextConfig) (Harness, error) {
	kind := ctx.Harness
	if kind == "" {
		kind = DefaultHarness
	}
	h, ok := harnesses[kind]
	if !ok {
		return nil, fmt.Errorf("unknown harness %q", kind)
	}
	return h, nil
}

// GroupByCwd groups sessions into projects by working directory (falling back
// to the session's storage directory when no cwd was recorded), newest first.
// It is how non-Claude harnesses, which don't store one folder per project in
// a uniform way, build the Project View, and how a merged context combines
// harnesses.
func GroupByCwd(sessions []SessionSummary) []ProjectSummary {
	idx := map[string]int{}
	var projects []ProjectSummary
	for _, s := range sessions {
		key := s.Cwd
		if key == "" {
			key = s.ProjectDir
		}
		i, ok := idx[key]
		if !ok {
			i = len(projects)
			idx[key] = i
			projects = append(projects, ProjectSummary{Cwd: key, DirName: s.ProjectDir})
		}
		p := &projects[i]
		p.Sessions = append(p.Sessions, s)
		p.TotalCost += s.CostUSD
		p.TotalTokens += s.Tokens
		if s.NoCost {
			p.UnknownCost++
		}
		if s.LastActive.After(p.LastActive) {
			p.LastActive = s.LastActive
			if s.GitBranch != "" {
				p.GitBranch = s.GitBranch
			}
		}
	}
	for i := range projects {
		ss := projects[i].Sessions
		sort.Slice(ss, func(a, b int) bool { return ss[a].LastActive.After(ss[b].LastActive) })
	}
	sort.Slice(projects, func(a, b int) bool { return projects[a].LastActive.After(projects[b].LastActive) })
	return projects
}
