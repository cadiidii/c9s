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

// codexHarness is OpenAI Codex CLI: <home>/sessions/YYYY/MM/DD/rollout-<ts>-<id>.jsonl.
// The home dir is the context's dir, else $CODEX_HOME, else ~/.codex. Real user
// prompts are "item_completed" UserMessage events (the user-role response_item
// lines are injected context, not prompts); tokens come from the last
// cumulative "token_count" event; names come from <home>/session_index.jsonl.
// Codex records no cost, so sessions are flagged NoCost.
type codexHarness struct{}

func init() { registerHarness(codexHarness{}) }

func (codexHarness) Kind() string { return "codex" }

func (codexHarness) Caps() Capabilities {
	return Capabilities{
		HasCost: false, HasQueries: true, CanDelete: true,
		DeleteNote: "Codex also keeps its own index; it may still list this session",
	}
}

func codexHome(ctx ContextConfig) string {
	if ctx.Dir != "" {
		return ResolveBaseDir(ctx.Dir)
	}
	if d := os.Getenv("CODEX_HOME"); d != "" {
		return ResolveBaseDir(d)
	}
	return ResolveBaseDir("~/.codex")
}

type codexTokens struct {
	TotalTokens int64 `json:"total_tokens"`
}

type codexLine struct {
	Timestamp string `json:"timestamp"`
	Type      string `json:"type"`
	Payload   struct {
		Type  string `json:"type"`
		ID    string `json:"id"`
		Cwd   string `json:"cwd"`
		Model string `json:"model"`
		Role  string `json:"role"`
		Info  *struct {
			Total codexTokens `json:"total_token_usage"`
		} `json:"info"`
		Item *struct {
			Type    string `json:"type"`
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"item"`
	} `json:"payload"`
}

func (l codexLine) when() time.Time {
	ts, _ := time.Parse(time.RFC3339Nano, l.Timestamp)
	return ts
}

// userText returns the prompt text if the line is a real user prompt.
func (l codexLine) userText() string {
	if l.Type == "event_msg" && l.Payload.Type == "item_completed" && l.Payload.Item != nil && l.Payload.Item.Type == "UserMessage" {
		var parts []string
		for _, c := range l.Payload.Item.Content {
			if c.Text != "" {
				parts = append(parts, c.Text)
			}
		}
		return strings.Join(parts, "\n")
	}
	return ""
}

func scanCodexLines(path string, fn func(codexLine)) error {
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
		var l codexLine
		if json.Unmarshal(raw, &l) != nil {
			continue
		}
		fn(l)
	}
	return sc.Err()
}

// codexNames reads session_index.jsonl; the last entry per id wins.
func codexNames(home string) map[string]string {
	names := map[string]string{}
	f, err := os.Open(filepath.Join(home, "session_index.jsonl"))
	if err != nil {
		return names
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
	for sc.Scan() {
		var e struct {
			ID   string `json:"id"`
			Name string `json:"thread_name"`
		}
		if json.Unmarshal(sc.Bytes(), &e) == nil && e.ID != "" && e.Name != "" {
			names[e.ID] = e.Name
		}
	}
	return names
}

type codexThread struct {
	Name, Branch, Title string
}

// codexThreads reads id -> name/branch/title from state_5.sqlite via the
// sqlite3 CLI in read-only mode. It is strictly optional: if sqlite3 or the
// database is missing, or the schema differs, it returns nothing and c9s
// carries on with the rollout files and session_index.jsonl alone. c9s never
// writes to Codex's database.
func codexThreads(home string) map[string]codexThread {
	out := map[string]codexThread{}
	db, _ := filepath.Glob(filepath.Join(home, "state_*.sqlite"))
	bin, err := exec.LookPath("sqlite3")
	if err != nil || len(db) == 0 {
		return out
	}
	sort.Strings(db)
	raw, err := exec.Command(bin, "-readonly", "-json", db[len(db)-1],
		"select id, coalesce(name,'') as name, coalesce(git_branch,'') as branch, substr(coalesce(title,''),1,300) as title from threads").Output()
	if err != nil || len(raw) == 0 {
		return out
	}
	var rows []struct {
		ID, Name, Branch, Title string
	}
	if json.Unmarshal(raw, &rows) != nil {
		return out
	}
	for _, r := range rows {
		out[r.ID] = codexThread{Name: r.Name, Branch: r.Branch, Title: r.Title}
	}
	return out
}

// ParseCodexSession summarises one rollout file.
func ParseCodexSession(path string) (SessionSummary, error) {
	s := SessionSummary{Harness: "codex", Path: path, NoCost: true, ProjectDir: filepath.Base(filepath.Dir(path))}
	base := strings.TrimSuffix(filepath.Base(path), ".jsonl")
	if len(base) >= 36 {
		s.ID = base[len(base)-36:] // rollout-<ts>-<uuid>
	} else {
		s.ID = base
	}
	err := scanCodexLines(path, func(l codexLine) {
		if ts := l.when(); ts.After(s.LastActive) {
			s.LastActive = ts
		}
		switch {
		case l.Type == "session_meta":
			if l.Payload.ID != "" {
				s.ID = l.Payload.ID
			}
			if l.Payload.Cwd != "" {
				s.Cwd = l.Payload.Cwd
			}
		case l.userText() != "":
			s.Exchanges++
			s.LastPrompt = truncate(l.userText(), 200)
		case l.Type == "response_item" && l.Payload.Type == "message" && l.Payload.Role == "assistant":
			s.Exchanges++
		case l.Type == "event_msg" && l.Payload.Type == "token_count" && l.Payload.Info != nil:
			s.Tokens = l.Payload.Info.Total.TotalTokens // cumulative: last wins
		}
	})
	if s.LastActive.IsZero() {
		if info, e := os.Stat(path); e == nil {
			s.LastActive = info.ModTime()
		}
	}
	return s, err
}

func (codexHarness) Scan(ctx ContextConfig) ([]ProjectSummary, error) {
	home := codexHome(ctx)
	var files []string
	_ = filepath.WalkDir(filepath.Join(home, "sessions"), func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(p, ".jsonl") {
			files = append(files, p)
		}
		return nil
	})
	names := codexNames(home)
	threads := codexThreads(home)
	var sessions []SessionSummary
	for _, r := range parseFiles(files, ParseCodexSession) {
		s := r.S
		if r.Err != nil && s.ID == "" {
			continue
		}
		// Name precedence: session_index thread_name, then the sqlite name,
		// then the first line of Codex's generated title.
		s.CustomTitle = names[s.ID]
		if th, ok := threads[s.ID]; ok {
			if s.CustomTitle == "" {
				s.CustomTitle = th.Name
			}
			if s.CustomTitle == "" {
				s.AITitle = truncate(strings.SplitN(th.Title, "\n", 2)[0], 80)
			}
			s.GitBranch = th.Branch
		}
		sessions = append(sessions, s)
	}
	return GroupByCwd(sessions), nil
}

// Queries buckets the session per user prompt. Codex has tokens but no cost,
// so each row carries its token delta and NoCost is set.
func (codexHarness) Queries(path string) ([]QueryCost, error) {
	var out []QueryCost
	var cur *QueryCost
	var total, startTotal int64
	models := map[string]bool{}
	flush := func() {
		if cur == nil {
			return
		}
		cur.Tokens = total - startTotal
		for m := range models {
			cur.Models = append(cur.Models, m)
		}
		sort.Strings(cur.Models)
		out = append(out, *cur)
		cur = nil
		models = map[string]bool{}
	}
	err := scanCodexLines(path, func(l codexLine) {
		switch {
		case l.userText() != "":
			flush()
			startTotal = total
			cur = &QueryCost{Index: len(out) + 1, Timestamp: l.when(), PromptSummary: truncate(l.userText(), 120), NoCost: true}
		case l.Type == "turn_context" && l.Payload.Model != "":
			models[l.Payload.Model] = true
		case l.Type == "event_msg" && l.Payload.Type == "token_count" && l.Payload.Info != nil:
			total = l.Payload.Info.Total.TotalTokens
		}
	})
	flush()
	return out, err
}

func codexCmd(ctx ContextConfig, dir string, args ...string) (*exec.Cmd, error) {
	bin, err := exec.LookPath("codex")
	if err != nil {
		return nil, fmt.Errorf("\"codex\" not found on PATH")
	}
	c := exec.Command(bin, args...)
	c.Env = os.Environ()
	if ctx.Dir != "" {
		c.Env = append(c.Env, "CODEX_HOME="+codexHome(ctx))
	}
	if dir != "" {
		c.Dir = dir
	}
	return c, nil
}

func (codexHarness) ResumeCmd(ctx ContextConfig, sess SessionSummary) (*exec.Cmd, error) {
	return codexCmd(ctx, sess.Cwd, "resume", sess.ID)
}

func (codexHarness) NewCmd(ctx ContextConfig, dir string) (*exec.Cmd, error) {
	return codexCmd(ctx, dir)
}
