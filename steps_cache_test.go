package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cucumber/godog"
)

func TestCacheFeatures(t *testing.T) {
	suite := godog.TestSuite{
		ScenarioInitializer: initCacheScenario,
		Options: &godog.Options{
			Format:   "pretty",
			Paths:    []string{"features/cache.feature"},
			TestingT: t,
		},
	}
	if suite.Run() != 0 {
		t.Fatal("non-zero status returned, failed to run feature tests")
	}
}

type cacheWorld struct {
	root, cachePath, sessionFile string
	cfg                          ContextConfig
	scanned                      []ProjectSummary
}

func initCacheScenario(ctx *godog.ScenarioContext) {
	w := &cacheWorld{}
	ctx.Before(func(c context.Context, sc *godog.Scenario) (context.Context, error) {
		*w = cacheWorld{}
		return c, nil
	})
	ctx.After(func(c context.Context, sc *godog.Scenario, err error) (context.Context, error) {
		theCache = nil
		if w.root != "" {
			os.RemoveAll(w.root)
		}
		return c, nil
	})

	setup := func() error {
		root, err := os.MkdirTemp("", "c9s-cache-*")
		if err != nil {
			return err
		}
		w.root = root
		if out, err := exec.Command("cp", "-R", "testdata/pi/sessions", filepath.Join(root, "sessions")).CombinedOutput(); err != nil {
			return fmt.Errorf("copy fixture: %v %s", err, out)
		}
		w.cfg = ContextConfig{Harness: "pi", Dir: filepath.Join(root, "sessions")}
		w.cachePath = filepath.Join(root, "cache", "index.json")
		w.sessionFile = filepath.Join(root, "sessions", "--tmp-alpha--", "2026-12-04T10-33-17-718Z_pi-aaaa.jsonl")
		return nil
	}
	ctx.Step(`^a copy of the pi fixture sessions and an empty summary cache$`, func() error {
		return setup()
	})
	ctx.Step(`^a copy of the pi fixture sessions and a corrupt summary cache$`, func() error {
		if err := setup(); err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(w.cachePath), 0o755); err != nil {
			return err
		}
		return os.WriteFile(w.cachePath, []byte("{not json"), 0o644)
	})
	scan := func() error {
		enableSummaryCache(w.cachePath)
		var err error
		w.scanned, err = piHarness{}.Scan(w.cfg)
		return err
	}
	ctx.Step(`^I scan the copy and save the cache$`, func() error {
		if err := scan(); err != nil {
			return err
		}
		flushSummaryCache()
		return nil
	})
	ctx.Step(`^the cached summary's last prompt has been replaced with "([^"]*)"$`, func(text string) error {
		data, err := os.ReadFile(w.cachePath)
		if err != nil {
			return fmt.Errorf("cache was not written: %w", err)
		}
		var f map[string]json.RawMessage
		if err := json.Unmarshal(data, &f); err != nil {
			return err
		}
		var entries map[string]map[string]any
		if err := json.Unmarshal(f["entries"], &entries); err != nil {
			return err
		}
		e, ok := entries[w.sessionFile]
		if !ok {
			return fmt.Errorf("no cache entry for %s", w.sessionFile)
		}
		e["summary"].(map[string]any)["LastPrompt"] = text
		f["entries"], _ = json.Marshal(entries)
		out, _ := json.Marshal(f)
		return os.WriteFile(w.cachePath, out, 0o644)
	})
	ctx.Step(`^I scan the copy again with the saved cache$`, func() error {
		theCache = nil
		return scan()
	})
	ctx.Step(`^the session file gets a new prompt "([^"]*)"$`, func(text string) error {
		f, err := os.OpenFile(w.sessionFile, os.O_APPEND|os.O_WRONLY, 0o644)
		if err != nil {
			return err
		}
		defer f.Close()
		_, err = fmt.Fprintf(f, `{"type":"message","id":"mx","timestamp":"2026-12-04T11:00:00.000Z","message":{"role":"user","content":[{"type":"text","text":%q}]}}`+"\n", text)
		return err
	})
	ctx.Step(`^the session's last prompt is "([^"]*)"$`, func(want string) error {
		if len(w.scanned) != 1 || len(w.scanned[0].Sessions) != 1 {
			return fmt.Errorf("unexpected scan: %+v", w.scanned)
		}
		if got := w.scanned[0].Sessions[0].LastPrompt; got != want {
			return fmt.Errorf("last prompt %q, want %q", got, want)
		}
		return nil
	})
	ctx.Step(`^the session file is deleted and the cache is saved again$`, func() error {
		if err := os.Remove(w.sessionFile); err != nil {
			return err
		}
		theCache = nil
		enableSummaryCache(w.cachePath)
		theCache.dirty = false
		flushSummaryCache()
		return nil
	})
	ctx.Step(`^the cache file no longer mentions the session file$`, func() error {
		data, err := os.ReadFile(w.cachePath)
		if err != nil {
			return err
		}
		if strings.Contains(string(data), "pi-aaaa.jsonl") {
			return fmt.Errorf("stale entry still cached: %s", data)
		}
		return nil
	})
}
