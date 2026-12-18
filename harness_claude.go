package main

import "os/exec"

// claudeHarness is Claude Code: <CLAUDE_CONFIG_DIR>/projects/<slug>/<id>.jsonl.
// The parsing lives in session.go / query_cost.go; this adapts it to Harness.
type claudeHarness struct{}

func init() { registerHarness(claudeHarness{}) }

func (claudeHarness) Kind() string { return "claude" }

func (claudeHarness) Scan(ctx ContextConfig) ([]ProjectSummary, error) {
	return ScanProjects(ResolveBaseDir(ctx.BaseDir))
}

func (claudeHarness) Queries(path string) ([]QueryCost, error) {
	return ParseSessionQueries(path)
}

func (claudeHarness) ResumeCmd(ctx ContextConfig, sess SessionSummary) (*exec.Cmd, error) {
	return buildResumeCmd(ctx, sess)
}

func (claudeHarness) NewCmd(ctx ContextConfig, dir string) (*exec.Cmd, error) {
	return buildNewSessionCmd(ctx, dir)
}

func (claudeHarness) Caps() Capabilities {
	return Capabilities{HasCost: true, HasQueries: true, CanDelete: true}
}
