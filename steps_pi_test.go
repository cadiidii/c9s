package main

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/cucumber/godog"
)

func TestPiFeatures(t *testing.T) {
	suite := godog.TestSuite{
		ScenarioInitializer: initPiScenario,
		Options: &godog.Options{
			Format:   "pretty",
			Paths:    []string{"features/harness_pi.feature"},
			TestingT: t,
		},
	}
	if suite.Run() != 0 {
		t.Fatal("non-zero status returned, failed to run feature tests")
	}
}

type piWorld struct {
	cfg      AppConfig
	piCtx    ContextConfig
	projects []ProjectSummary
	queries  []QueryCost

	fakeDir, recordFile, origPATH string
	sess                          SessionSummary
}

func absPath(p string) string {
	a, _ := filepath.Abs(p)
	return a
}

func (w *piWorld) piSession() (SessionSummary, error) {
	for _, p := range w.projects {
		for _, s := range p.Sessions {
			if s.Harness == "pi" {
				return s, nil
			}
		}
	}
	return SessionSummary{}, fmt.Errorf("no pi session scanned")
}

func initPiScenario(ctx *godog.ScenarioContext) {
	w := &piWorld{}
	ctx.Before(func(c context.Context, sc *godog.Scenario) (context.Context, error) {
		*w = piWorld{}
		return c, nil
	})
	ctx.After(func(c context.Context, sc *godog.Scenario, err error) (context.Context, error) {
		if w.origPATH != "" {
			os.Setenv("PATH", w.origPATH)
		}
		if w.fakeDir != "" {
			os.RemoveAll(w.fakeDir)
		}
		return c, nil
	})

	ctx.Step(`^the pi fixture sessions directory$`, func() error {
		w.piCtx = ContextConfig{Harness: "pi", Dir: absPath("testdata/pi/sessions")}
		return nil
	})
	ctx.Step(`^I scan the pi context$`, func() error {
		var err error
		w.projects, err = piHarness{}.Scan(w.piCtx)
		return err
	})
	ctx.Step(`^there is one project "([^"]*)" containing one pi session$`, func(cwd string) error {
		if len(w.projects) != 1 || w.projects[0].Cwd != cwd || len(w.projects[0].Sessions) != 1 {
			return fmt.Errorf("unexpected projects: %+v", w.projects)
		}
		return nil
	})
	ctx.Step(`^that session is named "([^"]*)" with id "([^"]*)"$`, func(name, id string) error {
		s := w.projects[0].Sessions[0]
		if s.Title() != name || s.ID != id {
			return fmt.Errorf("got name %q id %q", s.Title(), s.ID)
		}
		return nil
	})
	ctx.Step(`^that session's last prompt is "([^"]*)"$`, func(p string) error {
		if got := w.projects[0].Sessions[0].LastPrompt; got != p {
			return fmt.Errorf("last prompt %q", got)
		}
		return nil
	})
	ctx.Step(`^that session has (\d+) exchanges, (\d+) tokens and a cost of \$([\d.]+)$`, func(ex int, tok int64, cost float64) error {
		s := w.projects[0].Sessions[0]
		if s.Exchanges != ex || s.Tokens != tok || math.Abs(s.CostUSD-cost) > 1e-9 {
			return fmt.Errorf("got %d exchanges, %d tokens, $%v", s.Exchanges, s.Tokens, s.CostUSD)
		}
		return nil
	})
	ctx.Step(`^that session is labelled with the harness "([^"]*)"$`, func(k string) error {
		if got := w.projects[0].Sessions[0].Harness; got != k {
			return fmt.Errorf("harness %q", got)
		}
		return nil
	})
	ctx.Step(`^the pi session was still parsed in full$`, func() error {
		if len(w.projects) != 1 || w.projects[0].Sessions[0].Exchanges != 4 {
			return fmt.Errorf("damaged line broke parsing: %+v", w.projects)
		}
		return nil
	})

	ctx.Step(`^I open the per-query breakdown of the pi session$`, func() error {
		var err error
		w.queries, err = piHarness{}.Queries(filepath.Join(absPath("testdata/pi/sessions"), "--tmp-alpha--", "2026-12-04T10-33-17-718Z_pi-aaaa.jsonl"))
		return err
	})
	ctx.Step(`^there are (\d+) queries$`, func(n int) error {
		if len(w.queries) != n {
			return fmt.Errorf("got %d queries", len(w.queries))
		}
		return nil
	})
	ctx.Step(`^the query costs add up to \$([\d.]+)$`, func(want float64) error {
		var sum float64
		for _, q := range w.queries {
			sum += q.CostUSD
		}
		if math.Abs(sum-want) > 1e-9 {
			return fmt.Errorf("sum %v", sum)
		}
		return nil
	})
	ctx.Step(`^the first query's prompt is "([^"]*)"$`, func(p string) error {
		if w.queries[0].PromptSummary != p {
			return fmt.Errorf("got %q", w.queries[0].PromptSummary)
		}
		return nil
	})

	ctx.Step(`^a fake "pi" program that records how it was launched$`, func() error {
		dir, err := os.MkdirTemp("", "c9s-fakepi-*")
		if err != nil {
			return err
		}
		w.fakeDir = dir
		w.recordFile = filepath.Join(dir, "record.txt")
		script := "#!/bin/sh\n{ echo \"cwd=$(pwd -P)\"; for a in \"$@\"; do echo \"arg=$a\"; done; } > \"" + w.recordFile + "\"\n"
		if err := os.WriteFile(filepath.Join(dir, "pi"), []byte(script), 0o755); err != nil {
			return err
		}
		w.origPATH = os.Getenv("PATH")
		os.Setenv("PATH", dir+string(os.PathListSeparator)+w.origPATH)
		return nil
	})
	run := func(cfg AppConfig, s SessionSummary) error {
		s.Cwd = "/tmp" // fixture cwd does not exist on this machine
		w.sess = s
		cctx := cfg.ContextFor(s)
		h, err := HarnessFor(cctx)
		if err != nil {
			return err
		}
		c, err := h.ResumeCmd(cctx, s)
		if err != nil {
			return err
		}
		return c.Run()
	}
	ctx.Step(`^I resume the pi session and let it run$`, func() error {
		s, err := w.piSession()
		if err != nil {
			return err
		}
		return run(AppConfig{CurrentContext: "pi", Contexts: map[string]ContextConfig{"pi": w.piCtx}}, s)
	})
	ctx.Step(`^I resume the pi session from the merged view$`, func() error {
		s, err := w.piSession()
		if err != nil {
			return err
		}
		return run(w.cfg, s)
	})
	ctx.Step(`^pi was launched with "([^"]*)" and the session's file$`, func(flagArg string) error {
		data, err := os.ReadFile(w.recordFile)
		if err != nil {
			return fmt.Errorf("fake pi never ran: %w", err)
		}
		want := "arg=" + flagArg + "\narg=" + w.sess.Path
		if !strings.Contains(string(data), want) {
			return fmt.Errorf("record %q does not contain %q", data, want)
		}
		return nil
	})
	ctx.Step(`^pi was launched in the directory "([^"]*)"$`, func(dir string) error {
		data, _ := os.ReadFile(w.recordFile)
		want, _ := filepath.EvalSymlinks(dir)
		if !strings.Contains(string(data), "cwd="+want+"\n") {
			return fmt.Errorf("record %q, want cwd %s", data, want)
		}
		return nil
	})

	ctx.Step(`^contexts for Claude Code and pi fixtures$`, func() error {
		w.cfg = AppConfig{CurrentContext: AllContext, Contexts: map[string]ContextConfig{
			"work": {Alias: "claude-work", BaseDir: absPath("testdata/claude")},
			"pi":   {Harness: "pi", Dir: absPath("testdata/pi/sessions")},
		}}
		return nil
	})
	ctx.Step(`^contexts for two Claude Code profiles$`, func() error {
		w.cfg = AppConfig{CurrentContext: "work", Contexts: map[string]ContextConfig{
			"work":     {Alias: "claude-work", BaseDir: "/x"},
			"personal": {Alias: "claude-personal", BaseDir: "/y"},
		}}
		return nil
	})
	ctx.Step(`^I scan every context together$`, func() error {
		var err error
		w.projects, err = scanAll(w.cfg)
		return err
	})
	ctx.Step(`^there is one project "([^"]*)" with sessions from the harnesses "([^"]*)"$`, func(cwd, kinds string) error {
		if len(w.projects) != 1 || w.projects[0].Cwd != cwd {
			return fmt.Errorf("projects: %+v", w.projects)
		}
		var got []string
		for _, s := range w.projects[0].Sessions {
			got = append(got, s.Harness)
		}
		sort.Strings(got)
		if strings.Join(got, ", ") != kinds {
			return fmt.Errorf("harnesses %v, want %s", got, kinds)
		}
		return nil
	})
	ctx.Step(`^the screen for that merged view matches the saved snapshot "([^"]*)"$`, func(name string) error {
		// Pin times so the relative-time column is stable.
		now := time.Now()
		for i := range w.projects {
			w.projects[i].LastActive = now.Add(-2 * time.Hour)
			for j := range w.projects[i].Sessions {
				w.projects[i].Sessions[j].LastActive = now.Add(-time.Duration(j+1) * 2 * time.Hour)
			}
		}
		m := layoutModel(0)
		m.config = w.cfg
		m.projects = w.projects
		screen := normalizeScreen(ansi.Strip(resize(m, 100, 12).View()))
		path := filepath.Join("testdata", "golden", name+".golden")
		if updateGolden() {
			return os.WriteFile(path, []byte(screen), 0o644)
		}
		want, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("missing snapshot (run go test -update): %w", err)
		}
		if string(want) != screen {
			return fmt.Errorf("screen differs\n--- want ---\n%s\n--- got ---\n%s", want, screen)
		}
		return nil
	})
	ctx.Step(`^the context list does not include "([^"]*)"$`, func(k string) error {
		m := layoutModel(0)
		m.config = w.cfg
		for _, key := range m.contextKeys() {
			if key == k {
				return fmt.Errorf("unexpected context %q", k)
			}
		}
		return nil
	})
	ctx.Step(`^the context list starts with "([^"]*)"$`, func(k string) error {
		m := layoutModel(0)
		m.config = w.cfg
		if keys := m.contextKeys(); keys[0] != k {
			return fmt.Errorf("keys %v", keys)
		}
		return nil
	})
}
