package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// piHarness is pi (https://pi.dev): <sessions dir>/--<cwd-slug>--/<ts>_<id>.jsonl.
// The first line is a {"type":"session"} header carrying id and cwd; the
// display name comes from the latest "session_info" entry; assistant messages
// (and standalone "usage" entries) carry per-turn tokens and cost that pi
// computed itself. A session file is treated as one linear conversation
// (branches made with /tree are all counted).
type piHarness struct{}

func init() { registerHarness(piHarness{}) }

func (piHarness) Kind() string { return "pi" }

func (piHarness) Caps() Capabilities {
	return Capabilities{HasCost: true, HasQueries: true, CanDelete: true}
}

// piSessionsDir resolves where pi keeps sessions for a context.
func piSessionsDir(ctx ContextConfig) string {
	if ctx.Dir != "" {
		return ResolveBaseDir(ctx.Dir)
	}
	if d := os.Getenv("PI_CODING_AGENT_SESSION_DIR"); d != "" {
		return ResolveBaseDir(d)
	}
	return ResolveBaseDir("~/.pi/agent/sessions")
}

type piCost struct {
	Total float64 `json:"total"`
}

type piUsage struct {
	TotalTokens int64  `json:"totalTokens"`
	Cost        piCost `json:"cost"`
}

type piLine struct {
	Type      string   `json:"type"`
	ID        string   `json:"id"`
	Timestamp string   `json:"timestamp"`
	Cwd       string   `json:"cwd"`
	Name      string   `json:"name"`
	Provider  string   `json:"provider"`
	Model     string   `json:"model"`
	Usage     *piUsage `json:"usage"` // standalone "usage" entries
	Message   *struct {
		Role    string          `json:"role"`
		Model   string          `json:"model"`
		Content json.RawMessage `json:"content"`
		Usage   *piUsage        `json:"usage"`
	} `json:"message"`
}

func (l piLine) when() time.Time {
	ts, _ := time.Parse(time.RFC3339Nano, l.Timestamp)
	return ts
}

func scanPiLines(path string, fn func(piLine)) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 64*1024*1024)
	for sc.Scan() {
		raw := sc.Bytes()
		if len(raw) == 0 {
			continue
		}
		var l piLine
		if json.Unmarshal(raw, &l) != nil {
			continue // truncated/odd lines are skipped, never fatal
		}
		fn(l)
	}
	return sc.Err()
}

// ParsePiSession summarises one pi session file.
func ParsePiSession(path string) (SessionSummary, error) {
	s := SessionSummary{Harness: "pi", Path: path, ProjectDir: filepath.Base(filepath.Dir(path))}
	base := strings.TrimSuffix(filepath.Base(path), ".jsonl")
	if _, id, ok := strings.Cut(base, "_"); ok {
		s.ID = id // fallback; the header's id wins below
	} else {
		s.ID = base
	}
	err := scanPiLines(path, func(l piLine) {
		if ts := l.when(); ts.After(s.LastActive) {
			s.LastActive = ts
		}
		switch l.Type {
		case "session":
			if l.ID != "" {
				s.ID = l.ID
			}
			if l.Cwd != "" {
				s.Cwd = l.Cwd
			}
		case "session_info":
			if l.Name != "" {
				s.CustomTitle = l.Name
			}
		case "usage":
			if l.Usage != nil {
				s.Tokens += l.Usage.TotalTokens
				s.CostUSD += l.Usage.Cost.Total
			}
		case "message":
			if l.Message == nil {
				return
			}
			switch l.Message.Role {
			case "user":
				s.Exchanges++
				if t := extractText(l.Message.Content); t != "" {
					s.LastPrompt = truncate(t, 200)
				}
			case "assistant":
				s.Exchanges++
				if u := l.Message.Usage; u != nil {
					s.Tokens += u.TotalTokens
					s.CostUSD += u.Cost.Total
				}
			}
		}
	})
	if s.LastActive.IsZero() {
		if info, e := os.Stat(path); e == nil {
			s.LastActive = info.ModTime()
		}
	}
	return s, err
}

func (piHarness) Scan(ctx ContextConfig) ([]ProjectSummary, error) {
	files, err := filepath.Glob(filepath.Join(piSessionsDir(ctx), "*", "*.jsonl"))
	if err != nil {
		return nil, err
	}
	var sessions []SessionSummary
	for _, r := range parseFiles(files, ParsePiSession) {
		if r.Err == nil || r.S.ID != "" {
			sessions = append(sessions, r.S)
		}
	}
	return GroupByCwd(sessions), nil
}

// Queries buckets the session into one row per user prompt. pi records real
// per-turn cost, so unlike Claude no rescaling is needed.
func (piHarness) Queries(path string) ([]QueryCost, error) {
	var out []QueryCost
	var cur *QueryCost
	models := map[string]bool{}
	flush := func() {
		if cur == nil {
			return
		}
		for m := range models {
			cur.Models = append(cur.Models, m)
		}
		sort.Strings(cur.Models)
		out = append(out, *cur)
		cur = nil
		models = map[string]bool{}
	}
	err := scanPiLines(path, func(l piLine) {
		switch {
		case l.Type == "message" && l.Message != nil && l.Message.Role == "user":
			t := extractText(l.Message.Content)
			if t == "" {
				return
			}
			flush()
			cur = &QueryCost{Index: len(out) + 1, Timestamp: l.when(), PromptSummary: truncate(t, 120)}
		case l.Type == "message" && l.Message != nil && l.Message.Role == "assistant" && cur != nil:
			if u := l.Message.Usage; u != nil {
				cur.Tokens += u.TotalTokens
				cur.CostUSD += u.Cost.Total
			}
			if l.Message.Model != "" {
				models[l.Message.Model] = true
			}
		case l.Type == "usage" && l.Usage != nil && cur != nil:
			cur.Tokens += l.Usage.TotalTokens
			cur.CostUSD += l.Usage.Cost.Total
		}
	})
	flush()
	return out, err
}

func piCmd(ctx ContextConfig, dir string, args ...string) (*exec.Cmd, error) {
	bin, err := exec.LookPath("pi")
	if err != nil {
		return nil, fmt.Errorf("\"pi\" not found on PATH")
	}
	c := exec.Command(bin, args...)
	c.Env = os.Environ()
	if ctx.Dir != "" {
		c.Env = append(c.Env, "PI_CODING_AGENT_SESSION_DIR="+piSessionsDir(ctx))
	}
	if dir != "" {
		c.Dir = dir
	}
	return c, nil
}

func (piHarness) ResumeCmd(ctx ContextConfig, sess SessionSummary) (*exec.Cmd, error) {
	return piCmd(ctx, sess.Cwd, "--session", sess.Path)
}

func (piHarness) NewCmd(ctx ContextConfig, dir string) (*exec.Cmd, error) {
	return piCmd(ctx, dir)
}
