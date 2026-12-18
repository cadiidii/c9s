package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/cucumber/godog"
)

func TestCodexFeatures(t *testing.T) {
	suite := godog.TestSuite{
		ScenarioInitializer: initCodexScenario,
		Options: &godog.Options{
			Format:   "pretty",
			Paths:    []string{"features/harness_codex.feature"},
			TestingT: t,
		},
	}
	if suite.Run() != 0 {
		t.Fatal("non-zero status returned, failed to run feature tests")
	}
}

type codexWorld struct {
	ctxCfg   ContextConfig
	projects []ProjectSummary
	queries  []QueryCost
	proj     ProjectSummary

	fakeDir, recordFile, origPATH string
	tmpHome                       string
}

func (w *codexWorld) session() SessionSummary { return w.projects[0].Sessions[0] }

func initCodexScenario(ctx *godog.ScenarioContext) {
	w := &codexWorld{}
	ctx.Before(func(c context.Context, sc *godog.Scenario) (context.Context, error) {
		*w = codexWorld{}
		return c, nil
	})
	ctx.After(func(c context.Context, sc *godog.Scenario, err error) (context.Context, error) {
		if w.origPATH != "" {
			os.Setenv("PATH", w.origPATH)
		}
		if w.fakeDir != "" {
			os.RemoveAll(w.fakeDir)
		}
		if w.tmpHome != "" {
			os.RemoveAll(w.tmpHome)
		}
		return c, nil
	})

	ctx.Step(`^the Codex fixture home directory$`, func() error {
		a, _ := filepath.Abs("testdata/codex")
		w.ctxCfg = ContextConfig{Harness: "codex", Dir: a}
		return nil
	})
	ctx.Step(`^I scan the Codex context$`, func() error {
		var err error
		w.projects, err = codexHarness{}.Scan(w.ctxCfg)
		return err
	})
	ctx.Step(`^there is one project "([^"]*)" containing one Codex session$`, func(cwd string) error {
		if len(w.projects) != 1 || w.projects[0].Cwd != cwd || len(w.projects[0].Sessions) != 1 {
			return fmt.Errorf("unexpected projects: %+v", w.projects)
		}
		return nil
	})
	ctx.Step(`^the Codex session is named "([^"]*)" with id "([^"]*)"$`, func(name, id string) error {
		s := w.session()
		if s.Title() != name || s.ID != id {
			return fmt.Errorf("got name %q id %q", s.Title(), s.ID)
		}
		return nil
	})
	ctx.Step(`^the Codex session's last prompt is "([^"]*)"$`, func(p string) error {
		if got := w.session().LastPrompt; got != p {
			return fmt.Errorf("last prompt %q", got)
		}
		return nil
	})
	ctx.Step(`^the Codex session has (\d+) exchanges and (\d+) tokens$`, func(ex int, tok int64) error {
		s := w.session()
		if s.Exchanges != ex || s.Tokens != tok {
			return fmt.Errorf("got %d exchanges, %d tokens", s.Exchanges, s.Tokens)
		}
		return nil
	})
	ctx.Step(`^the Codex session has no recorded cost$`, func() error {
		if !w.session().NoCost {
			return fmt.Errorf("expected NoCost")
		}
		return nil
	})
	ctx.Step(`^the Codex session is labelled with the harness "([^"]*)"$`, func(k string) error {
		if w.session().Harness != k {
			return fmt.Errorf("harness %q", w.session().Harness)
		}
		return nil
	})
	ctx.Step(`^the Codex session has exactly (\d+) user prompts$`, func(n int) error {
		// 4 exchanges = 2 prompts + 2 assistant replies; injected context must not add any.
		if got := w.session().Exchanges - 2; got != n {
			return fmt.Errorf("derived %d user prompts, exchanges=%d", got, w.session().Exchanges)
		}
		return nil
	})

	ctx.Step(`^I open the per-query breakdown of the Codex session$`, func() error {
		a, _ := filepath.Abs("testdata/codex/sessions/2026/12/04/rollout-2026-12-04T10-00-00-codex000-0000-0000-0000-000000000001.jsonl")
		var err error
		w.queries, err = codexHarness{}.Queries(a)
		return err
	})
	ctx.Step(`^there are 2 Codex queries with (\d+) and (\d+) tokens$`, func(a, b int64) error {
		if len(w.queries) != 2 || w.queries[0].Tokens != a || w.queries[1].Tokens != b {
			return fmt.Errorf("queries: %+v", w.queries)
		}
		return nil
	})
	ctx.Step(`^every Codex query shows an unknown cost$`, func() error {
		for _, q := range w.queries {
			if queryCost(q) != "—" {
				return fmt.Errorf("query %d cost %q", q.Index, queryCost(q))
			}
		}
		return nil
	})
	ctx.Step(`^the Codex query models are "([^"]*)"$`, func(m string) error {
		if got := strings.Join(w.queries[0].Models, ","); got != m {
			return fmt.Errorf("models %q", got)
		}
		return nil
	})

	ctx.Step(`^a project with one session costing \$([\d.]+) and one with no recorded cost$`, func(c float64) error {
		w.proj = GroupByCwd([]SessionSummary{
			{Cwd: "/p", CostUSD: c},
			{Cwd: "/p", NoCost: true},
		})[0]
		return nil
	})
	ctx.Step(`^the project cost reads "([^"]*)"$`, func(want string) error {
		if got := projectCost(w.proj); got != want {
			return fmt.Errorf("got %q", got)
		}
		return nil
	})
	ctx.Step(`^a project whose sessions all lack cost reads "([^"]*)"$`, func(want string) error {
		p := GroupByCwd([]SessionSummary{{Cwd: "/p", NoCost: true}, {Cwd: "/p", NoCost: true}})[0]
		if got := projectCost(p); got != want {
			return fmt.Errorf("got %q", got)
		}
		return nil
	})

	ctx.Step(`^a fake "codex" program that records how it was launched$`, func() error {
		dir, err := os.MkdirTemp("", "c9s-fakecodex-*")
		if err != nil {
			return err
		}
		w.fakeDir = dir
		w.recordFile = filepath.Join(dir, "record.txt")
		script := "#!/bin/sh\n{ echo \"cwd=$(pwd -P)\"; for a in \"$@\"; do echo \"arg=$a\"; done; } > \"" + w.recordFile + "\"\n"
		if err := os.WriteFile(filepath.Join(dir, "codex"), []byte(script), 0o755); err != nil {
			return err
		}
		w.origPATH = os.Getenv("PATH")
		os.Setenv("PATH", dir+string(os.PathListSeparator)+w.origPATH)
		return nil
	})
	ctx.Step(`^I resume the Codex session and let it run$`, func() error {
		s := w.session()
		s.Cwd = "/tmp" // fixture cwd does not exist on this machine
		c, err := codexHarness{}.ResumeCmd(w.ctxCfg, s)
		if err != nil {
			return err
		}
		return c.Run()
	})
	ctx.Step(`^codex was launched with "([^"]*)" and the session id$`, func(sub string) error {
		data, err := os.ReadFile(w.recordFile)
		if err != nil {
			return fmt.Errorf("fake codex never ran: %w", err)
		}
		if want := "arg=" + sub + "\narg=" + w.session().ID; !strings.Contains(string(data), want) {
			return fmt.Errorf("record %q lacks %q", data, want)
		}
		return nil
	})
	ctx.Step(`^codex was launched in the directory "([^"]*)"$`, func(dir string) error {
		data, _ := os.ReadFile(w.recordFile)
		want, _ := filepath.EvalSymlinks(dir)
		if !strings.Contains(string(data), "cwd="+want+"\n") {
			return fmt.Errorf("record %q, want cwd %s", data, want)
		}
		return nil
	})

	dbHome := func(name, title, branch string) error {
		if _, err := exec.LookPath("sqlite3"); err != nil {
			return godog.ErrPending // optional dependency of the feature itself
		}
		home, err := os.MkdirTemp("", "c9s-codexdb-*")
		if err != nil {
			return err
		}
		w.tmpHome = home
		if out, err := exec.Command("cp", "-R", "testdata/codex/sessions", filepath.Join(home, "sessions")).CombinedOutput(); err != nil {
			return fmt.Errorf("copy: %v %s", err, out)
		}
		sql := fmt.Sprintf("create table threads(id text, name text, title text, git_branch text); insert into threads values('codex000-0000-0000-0000-000000000001','%s','%s\nsecond line of the title','%s');", name, title, branch)
		if out, err := exec.Command("sqlite3", filepath.Join(home, "state_5.sqlite"), sql).CombinedOutput(); err != nil {
			return fmt.Errorf("sqlite3: %v %s", err, out)
		}
		w.ctxCfg = ContextConfig{Harness: "codex", Dir: home}
		return nil
	}
	ctx.Step(`^a Codex home with no session index whose thread database titles the fixture session "([^"]*)" on branch "([^"]*)"$`, func(title, branch string) error {
		return dbHome("", title, branch)
	})
	ctx.Step(`^a Codex home with no session index whose thread database names the fixture session "([^"]*)" and titles it "([^"]*)"$`, func(name, title string) error {
		return dbHome(name, title, "")
	})
	ctx.Step(`^the Codex session is on the git branch "([^"]*)"$`, func(b string) error {
		if got := w.session().GitBranch; got != b {
			return fmt.Errorf("branch %q", got)
		}
		return nil
	})
	ctx.Step(`^the delete confirmation for the Codex session mentions Codex's own index$`, func() error {
		m := layoutModel(0)
		m.config = AppConfig{CurrentContext: "codex", Contexts: map[string]ContextConfig{"codex": w.ctxCfg}}
		s := w.session()
		s.Context = "codex"
		m.confirmDelete = &s
		out := ansi.Strip(resize(m, 160, 12).View())
		if !strings.Contains(out, "own index") {
			return fmt.Errorf("no warning in:\n%s", out)
		}
		return nil
	})
}
