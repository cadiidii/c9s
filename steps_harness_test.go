package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/exp/teatest"
	"github.com/cucumber/godog"
)

// updateGolden reuses the -update flag that teatest already registers.
func updateGolden() bool {
	f := flag.Lookup("update")
	return f != nil && f.Value.String() == "true"
}

func TestHarnessFeatures(t *testing.T) {
	suite := godog.TestSuite{
		ScenarioInitializer: func(ctx *godog.ScenarioContext) { initHarnessScenario(t, ctx) },
		Options: &godog.Options{
			Format:   "pretty",
			Paths:    []string{"features/harness.feature"},
			TestingT: t,
		},
	}
	if suite.Run() != 0 {
		t.Fatal("non-zero status returned, failed to run feature tests")
	}
}

type harnessWorld struct {
	ctxCfg     ContextConfig
	h          Harness
	harnessErr error

	scanned []ProjectSummary

	fakeDir    string
	recordFile string
	origPATH   string
	sess       SessionSummary
	cmd        *exec.Cmd

	screen string
}

// fixedSessions are deterministic rows for snapshot tests. LastActive is hours
// ago so the relative-time column is stable across runs.
// snapshotNow is the pinned clock for snapshot tests.
var snapshotNow = time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)

func fixedSessions() model {
	now := snapshotNow
	proj := ProjectSummary{DirName: "p", Cwd: "/work/alpha"}
	for i, p := range []string{"fix the flaky test", "add pagination", "refactor config loader"} {
		proj.Sessions = append(proj.Sessions, SessionSummary{
			Harness:    "claude",
			ID:         fmt.Sprintf("aaaa%04d-0000-0000-0000-000000000000", i),
			Cwd:        "/work/alpha",
			LastPrompt: p,
			Exchanges:  10 * (i + 1),
			Tokens:     int64(1000 * (i + 1)),
			CostUSD:    float64(i+1) * 0.5,
			LastActive: now.Add(-time.Duration(i+1) * 2 * time.Hour),
		})
	}
	m := layoutModel(0)
	m.projects = []ProjectSummary{proj}
	return m
}

// staticInit runs a model in a real tea.Program without its filesystem Init.
type staticInit struct{ model }

func (s staticInit) Init() tea.Cmd { return nil }
func (s staticInit) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	next, cmd := s.model.Update(msg)
	return staticInit{next.(model)}, cmd
}

func initHarnessScenario(t *testing.T, ctx *godog.ScenarioContext) {
	w := &harnessWorld{}

	ctx.Before(func(c context.Context, sc *godog.Scenario) (context.Context, error) {
		*w = harnessWorld{}
		nowFunc = func() time.Time { return snapshotNow }
		return c, nil
	})
	ctx.After(func(c context.Context, sc *godog.Scenario, err error) (context.Context, error) {
		nowFunc = time.Now
		if w.origPATH != "" {
			os.Setenv("PATH", w.origPATH)
		}
		if w.fakeDir != "" {
			os.RemoveAll(w.fakeDir)
		}
		return c, nil
	})

	ctx.Step(`^a context configured without a harness$`, func() error {
		w.ctxCfg = ContextConfig{Alias: "claude-work", BaseDir: "~/.claude-work"}
		return nil
	})
	ctx.Step(`^a context configured with the harness "([^"]*)"$`, func(kind string) error {
		w.ctxCfg = ContextConfig{Harness: kind}
		return nil
	})
	ctx.Step(`^c9s picks the harness for that context$`, func() error {
		w.h, w.harnessErr = HarnessFor(w.ctxCfg)
		return nil
	})
	ctx.Step(`^the harness is "([^"]*)"$`, func(kind string) error {
		if w.harnessErr != nil {
			return w.harnessErr
		}
		if w.h.Kind() != kind {
			return fmt.Errorf("got harness %q, want %q", w.h.Kind(), kind)
		}
		return nil
	})
	ctx.Step(`^c9s reports that the harness "([^"]*)" is unknown$`, func(kind string) error {
		if w.harnessErr == nil || !strings.Contains(w.harnessErr.Error(), kind) {
			return fmt.Errorf("expected unknown-harness error naming %q, got %v", kind, w.harnessErr)
		}
		return nil
	})

	ctx.Step(`^a real Claude Code session file on disk$`, func() error {
		base, err := os.MkdirTemp("", "c9s-harness-*")
		if err != nil {
			return err
		}
		w.fakeDir = base
		dir := filepath.Join(base, "projects", "-tmp-x")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		line := `{"type":"user","cwd":"/tmp/x","timestamp":"2026-01-01T00:00:00Z","message":{"role":"user","content":"hello"}}` + "\n"
		w.ctxCfg = ContextConfig{BaseDir: base}
		return os.WriteFile(filepath.Join(dir, "s1.jsonl"), []byte(line), 0o644)
	})
	ctx.Step(`^I scan projects for that context$`, func() error {
		h, err := HarnessFor(w.ctxCfg)
		if err != nil {
			return err
		}
		w.scanned, err = h.Scan(w.ctxCfg)
		return err
	})
	ctx.Step(`^every session is labelled with the harness "([^"]*)"$`, func(kind string) error {
		n := 0
		for _, p := range w.scanned {
			for _, s := range p.Sessions {
				n++
				if s.Harness != kind {
					return fmt.Errorf("session %s has harness %q, want %q", s.ID, s.Harness, kind)
				}
			}
		}
		if n == 0 {
			return fmt.Errorf("no sessions scanned")
		}
		return nil
	})

	ctx.Step(`^a fake "claude" program that records how it was launched$`, func() error {
		dir, err := os.MkdirTemp("", "c9s-fake-*")
		if err != nil {
			return err
		}
		w.fakeDir = dir
		w.recordFile = filepath.Join(dir, "record.txt")
		script := "#!/bin/sh\n{ echo \"cwd=$(pwd -P)\"; echo \"cfg=$CLAUDE_CONFIG_DIR\"; echo \"argc=$#\"; for a in \"$@\"; do echo \"arg=$a\"; done; } > \"" + w.recordFile + "\"\n"
		if err := os.WriteFile(filepath.Join(dir, "claude"), []byte(script), 0o755); err != nil {
			return err
		}
		w.origPATH = os.Getenv("PATH")
		os.Setenv("PATH", dir+string(os.PathListSeparator)+w.origPATH)
		w.ctxCfg = ContextConfig{Alias: "no-such-alias", BaseDir: "/tmp/c9s-cfg"}
		return nil
	})
	ctx.Step(`^a Claude Code session in the directory "([^"]*)"$`, func(dir string) error {
		w.sess = SessionSummary{Harness: "claude", ID: "11111111-2222-3333-4444-555555555555", Cwd: dir}
		return nil
	})
	ctx.Step(`^I resume that session through its harness and let it run$`, func() error {
		h, err := HarnessFor(w.ctxCfg)
		if err != nil {
			return err
		}
		c, err := h.ResumeCmd(w.ctxCfg, w.sess)
		if err != nil {
			return err
		}
		return c.Run()
	})
	ctx.Step(`^I start a new session in "([^"]*)" through the harness and let it run$`, func(dir string) error {
		h, err := HarnessFor(w.ctxCfg)
		if err != nil {
			return err
		}
		c, err := h.NewCmd(w.ctxCfg, dir)
		if err != nil {
			return err
		}
		return c.Run()
	})
	record := func() (map[string][]string, error) {
		data, err := os.ReadFile(w.recordFile)
		if err != nil {
			return nil, fmt.Errorf("fake program never ran: %w", err)
		}
		out := map[string][]string{}
		for _, l := range strings.Split(strings.TrimSpace(string(data)), "\n") {
			k, v, _ := strings.Cut(l, "=")
			out[k] = append(out[k], v)
		}
		return out, nil
	}
	ctx.Step(`^the fake program was launched with the arguments "([^"]*)" and the session id$`, func(flagArg string) error {
		r, err := record()
		if err != nil {
			return err
		}
		got := r["arg"]
		if len(got) != 2 || got[0] != flagArg || got[1] != w.sess.ID {
			return fmt.Errorf("args = %v, want [%s %s]", got, flagArg, w.sess.ID)
		}
		return nil
	})
	ctx.Step(`^the fake program was launched with no arguments$`, func() error {
		r, err := record()
		if err != nil {
			return err
		}
		if r["argc"][0] != "0" {
			return fmt.Errorf("argc = %v, want 0", r["argc"])
		}
		return nil
	})
	ctx.Step(`^the fake program was launched in the directory "([^"]*)"$`, func(dir string) error {
		r, err := record()
		if err != nil {
			return err
		}
		want, _ := filepath.EvalSymlinks(dir)
		if r["cwd"][0] != want {
			return fmt.Errorf("cwd = %q, want %q", r["cwd"][0], want)
		}
		return nil
	})
	ctx.Step(`^the fake program saw the context's isolated config directory$`, func() error {
		r, err := record()
		if err != nil {
			return err
		}
		if r["cfg"][0] != "/tmp/c9s-cfg" {
			return fmt.Errorf("CLAUDE_CONFIG_DIR = %q", r["cfg"][0])
		}
		return nil
	})

	var tm *teatest.TestModel
	ctx.Step(`^a running c9s program on a (\d+) by (\d+) terminal showing three fixed sessions$`, func(cols, rows int) error {
		tm = teatest.NewTestModel(t, staticInit{fixedSessions()}, teatest.WithInitialTermSize(cols, rows))
		return nil
	})
	ctx.Step(`^I wait for the Session View and quit$`, func() error {
		// The model renders on the first WindowSizeMsg; quit once it shows.
		time.Sleep(200 * time.Millisecond)
		tm.Send(tea.KeyMsg{Type: tea.KeyCtrlC})
		out := tm.FinalModel(t, teatest.WithFinalTimeout(3*time.Second))
		w.screen = normalizeScreen(ansi.Strip(out.View()))
		return nil
	})
	ctx.Step(`^the screen matches the saved snapshot "([^"]*)"$`, func(name string) error {
		path := filepath.Join("testdata", "golden", name+".golden")
		if updateGolden() {
			return os.WriteFile(path, []byte(w.screen), 0o644)
		}
		want, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("missing snapshot (run go test -update): %w", err)
		}
		if string(want) != w.screen {
			return fmt.Errorf("screen differs from %s\n--- want ---\n%s\n--- got ---\n%s", path, want, w.screen)
		}
		return nil
	})
}

// normalizeScreen trims trailing spaces per line so snapshots are not
// sensitive to padding.
func normalizeScreen(s string) string {
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRight(l, " ")
	}
	return strings.Join(lines, "\n")
}
