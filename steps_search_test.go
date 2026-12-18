package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/cucumber/godog"
)

func TestSearchFeatures(t *testing.T) {
	suite := godog.TestSuite{
		ScenarioInitializer: initSearchScenario,
		Options: &godog.Options{
			Format:   "pretty",
			Paths:    []string{"features/search.feature"},
			TestingT: t,
		},
	}
	if suite.Run() != 0 {
		t.Fatal("non-zero status returned, failed to run feature tests")
	}
}

type searchWorld struct {
	m        model
	tmp      string
	sessions []SessionSummary
}

// key sends a key the way a real keypress would.
func searchKey(m model, k string) model {
	var msg tea.KeyMsg
	switch k {
	case "esc":
		msg = tea.KeyMsg{Type: tea.KeyEsc}
	case "enter":
		msg = tea.KeyMsg{Type: tea.KeyEnter}
	default:
		msg = tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)}
	}
	next, _ := m.Update(msg)
	return next.(model)
}

func typeText(m model, text string) model {
	for _, r := range text {
		m = searchKey(m, string(r))
	}
	return m
}

func (w *searchWorld) rebuild() {
	w.m.projects = GroupByCwd(w.sessions)
	w.m.sessionFilterProj = -1
	w.m.activeView = viewSessions
}

func initSearchScenario(ctx *godog.ScenarioContext) {
	w := &searchWorld{}
	ctx.Before(func(c context.Context, sc *godog.Scenario) (context.Context, error) {
		*w = searchWorld{}
		return c, nil
	})
	ctx.After(func(c context.Context, sc *godog.Scenario, err error) (context.Context, error) {
		if w.tmp != "" {
			os.RemoveAll(w.tmp)
		}
		return c, nil
	})

	ctx.Step(`^sessions from every harness$`, func(t *godog.Table) error {
		m := layoutModel(0)
		m.config = AppConfig{CurrentContext: AllContext, Contexts: map[string]ContextConfig{
			"work":  {Alias: "claude-work", BaseDir: "/x"},
			"pi":    {Harness: "pi", Dir: "/y"},
			"codex": {Harness: "codex", Dir: "/z"},
		}}
		w.m = resize(m, 140, 20)
		for i, row := range t.Rows {
			if i == 0 {
				continue
			}
			c := row.Cells
			w.sessions = append(w.sessions, SessionSummary{
				Harness: c[0].Value, ID: c[1].Value, Context: map[string]string{"claude": "work", "pi": "pi", "codex": "codex"}[c[0].Value],
				CustomTitle: c[2].Value, Cwd: c[3].Value, GitBranch: c[4].Value, LastPrompt: c[5].Value,
				Path: filepath.Join("/nonexistent", c[1].Value+".jsonl"), LastActive: time.Now(),
			})
		}
		w.rebuild()
		return nil
	})

	ctx.Step(`^real transcript files for those sessions$`, func() error {
		dir, err := os.MkdirTemp("", "c9s-search-*")
		if err != nil {
			return err
		}
		w.tmp = dir
		lines := map[string]string{
			"c-111111": `{"type":"user","message":{"role":"user","content":"claude prompt about login"}}`,
			"p-222222": `{"type":"message","message":{"role":"user","content":[{"type":"text","text":"second prompt to pi"}]}}`,
			"x-333333": `{"type":"event_msg","payload":{"item":{"type":"UserMessage","content":[{"text":"codex Second question"}]}}}`,
		}
		for i := range w.sessions {
			p := filepath.Join(dir, w.sessions[i].ID+".jsonl")
			if err := os.WriteFile(p, []byte(lines[w.sessions[i].ID]+"\n"), 0o644); err != nil {
				return err
			}
			w.sessions[i].Path = p
		}
		w.rebuild()
		return nil
	})

	ctx.Step(`^I filter the sessions by "([^"]*)"$`, func(q string) error {
		w.m.filterQuery = ""
		w.m = typeText(searchKey(w.m, "/"), q)
		w.m = searchKey(w.m, "enter")
		return nil
	})
	ctx.Step(`^I filter the projects by "([^"]*)"$`, func(q string) error {
		w.m.activeView = viewProjects
		w.m = typeText(searchKey(w.m, "/"), q)
		w.m = searchKey(w.m, "enter")
		return nil
	})
	ids := func() string {
		var out []string
		for _, s := range w.m.visibleSessions() {
			out = append(out, s.ID)
		}
		sort.Strings(out)
		return strings.Join(out, ",")
	}
	ctx.Step(`^the listed sessions are "([^"]*)"$`, func(want string) error {
		if got := ids(); got != want {
			return fmt.Errorf("listed %q, want %q", got, want)
		}
		return nil
	})
	ctx.Step(`^no sessions are listed$`, func() error {
		if got := ids(); got != "" {
			return fmt.Errorf("listed %q", got)
		}
		return nil
	})
	ctx.Step(`^the listed projects are "([^"]*)"$`, func(want string) error {
		var out []string
		for _, p := range w.m.visibleProjects() {
			out = append(out, p.Cwd)
		}
		sort.Strings(out)
		if got := strings.Join(out, ","); got != want {
			return fmt.Errorf("projects %q, want %q", got, want)
		}
		return nil
	})

	ctx.Step(`^I run the command "(:[^"]*)"$`, func(cmd string) error {
		m := typeText(searchKey(w.m, ":"), strings.TrimPrefix(cmd, ":"))
		next, run := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
		m = next.(model)
		if run == nil {
			return fmt.Errorf("command %q did not start a search", cmd)
		}
		next, _ = m.Update(run()) // run the background search to completion
		w.m = next.(model)
		return nil
	})
	ctx.Step(`^I press "([^"]*)"$`, func(k string) error {
		w.m = searchKey(w.m, k)
		return nil
	})
	ctx.Step(`^each listed session shows how many lines matched and a snippet around the match$`, func() error {
		out := ansi.Strip(w.m.View())
		for _, want := range []string{"[1] ", "second prompt to pi", "Second question"} {
			if !strings.Contains(out, want) {
				return fmt.Errorf("screen lacks %q:\n%s", want, out)
			}
		}
		return nil
	})
	ctx.Step(`^the match snippets contain no JSON punctuation$`, func() error {
		for _, line := range strings.Split(ansi.Strip(w.m.View()), "\n") {
			if strings.Contains(line, "[1] ") && strings.ContainsAny(strings.SplitN(line, "[1] ", 2)[1], "{}\"\\\\") {
				return fmt.Errorf("snippet has JSON punctuation: %q", line)
			}
		}
		return nil
	})
	ctx.Step(`^an age of (\d+) minutes reads "([^"]*)"$`, func(mins int, want string) error {
		now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
		old := nowFunc
		nowFunc = func() time.Time { return now }
		defer func() { nowFunc = old }()
		if got := relTime(now.Add(-time.Duration(mins) * time.Minute)); got != want {
			return fmt.Errorf("got %q, want %q", got, want)
		}
		return nil
	})
	ctx.Step(`^the screen says no sessions contain "([^"]*)"$`, func(q string) error {
		if out := ansi.Strip(w.m.View()); !strings.Contains(out, "No sessions contain \""+q+"\"") {
			return fmt.Errorf("screen:\n%s", out)
		}
		return nil
	})

	ctx.Step(`^the merged context with a Claude Code, pi and Codex context$`, func() error {
		m := layoutModel(0)
		m.config = AppConfig{CurrentContext: AllContext, Contexts: map[string]ContextConfig{
			"work":  {Alias: "claude-work", BaseDir: "/x"},
			"pi":    {Harness: "pi", Dir: "/y"},
			"codex": {Harness: "codex", Dir: "/z"},
		}}
		w.m = resize(m, 140, 20)
		w.sessions = []SessionSummary{{Harness: "claude", Context: "work", ID: "c-1", Cwd: "/tmp", Path: "/tmp/c-1.jsonl", LastActive: time.Now()}}
		w.rebuild()
		return nil
	})
	ctx.Step(`^I press "n" on the first session$`, func() error {
		w.m = searchKey(w.m, "n")
		return nil
	})
	ctx.Step(`^c9s asks which harness to start, offering claude, pi and codex$`, func() error {
		out := ansi.Strip(w.m.View())
		if w.m.pickingNew == nil {
			return fmt.Errorf("no harness question pending")
		}
		for _, want := range []string{"<c> claude", "<p> pi", "<x> codex"} {
			if !strings.Contains(out, want) {
				return fmt.Errorf("prompt lacks %q:\n%s", want, out)
			}
		}
		return nil
	})
	ctx.Step(`^pressing "z" keeps asking$`, func() error {
		m := searchKey(w.m, "z")
		if m.pickingNew == nil {
			return fmt.Errorf("question was dismissed by an invalid key")
		}
		return nil
	})
	ctx.Step(`^pressing "esc" cancels the question$`, func() error {
		if m := searchKey(w.m, "esc"); m.pickingNew != nil {
			return fmt.Errorf("question still pending")
		}
		return nil
	})
	ctx.Step(`^pressing "p" starts a pi session in that session's directory$`, func() error {
		pickCtx, ok := w.m.contextForHarness("pi", w.m.pickingNew.ref)
		if !ok || pickCtx.Harness != "pi" {
			return fmt.Errorf("no pi context chosen: %+v", pickCtx)
		}
		next, cmd := w.m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("p")})
		if next.(model).pickingNew != nil || cmd == nil {
			return fmt.Errorf("pi session was not started")
		}
		return nil
	})
}
