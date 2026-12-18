package main

import (
	"bufio"
	"bytes"
	"fmt"
	"os"
	"runtime"
	"sort"
	"strings"
	"sync"
)

// ------------------------------------------------------------------
// "/" filter: k9s-style live filtering by name, id, prompt, project...
// ------------------------------------------------------------------

// queryTerms splits a filter into lower-cased terms. All terms must match
// (AND). "harness:pi" (or "h:pi") restricts to one harness.
func queryTerms(q string) (terms []string, harness string) {
	for _, t := range strings.Fields(strings.ToLower(q)) {
		switch {
		case strings.HasPrefix(t, "harness:"):
			harness = strings.TrimPrefix(t, "harness:")
		case strings.HasPrefix(t, "h:"):
			harness = strings.TrimPrefix(t, "h:")
		default:
			terms = append(terms, t)
		}
	}
	return
}

func containsAll(hay string, terms []string) bool {
	for _, t := range terms {
		if !strings.Contains(hay, t) {
			return false
		}
	}
	return true
}

func harnessOf(s SessionSummary) string {
	if s.Harness == "" {
		return DefaultHarness
	}
	return s.Harness
}

// sessionMatches reports whether a session satisfies the "/" filter. The
// searchable text is the displayed name (incl. c9s labels), id, last prompt,
// project path, git branch and harness.
func (m model) sessionMatches(s SessionSummary, q string) bool {
	terms, h := queryTerms(q)
	if h != "" && harnessOf(s) != h {
		return false
	}
	hay := strings.ToLower(strings.Join([]string{
		m.sessionName(s), s.ID, s.LastPrompt, sessionProject(s), s.GitBranch, harnessOf(s),
	}, "\n"))
	return containsAll(hay, terms)
}

// projectMatches matches a project by its path, harnesses, or any of its
// sessions' names, ids and branches, so a session name found in the Projects
// view surfaces its project.
func (m model) projectMatches(p ProjectSummary, q string) bool {
	terms, h := queryTerms(q)
	if h != "" && !projectHasHarness(p, h) {
		return false
	}
	var b strings.Builder
	b.WriteString(p.Cwd + "\n" + p.GitBranch + "\n" + harnessKinds(p) + "\n")
	for _, s := range p.Sessions {
		b.WriteString(m.sessionName(s) + "\n" + s.ID + "\n" + s.GitBranch + "\n")
	}
	return containsAll(strings.ToLower(b.String()), terms)
}

// ------------------------------------------------------------------
// ":grep <text>": full-text search through the transcripts
// ------------------------------------------------------------------

// GrepHit is one session whose transcript contains the search text.
type GrepHit struct {
	Path    string
	Count   int    // matching lines
	Snippet string // context around the first match
}

// GrepSessions case-insensitively searches each session file for text, in
// parallel, and returns hits keyed by session path. It matches against the raw
// transcript line, so it covers prompts, replies and tool output; structural
// JSON keys can occasionally match too, so prefer distinctive terms.
func GrepSessions(sessions []SessionSummary, text string) map[string]GrepHit {
	hits := map[string]GrepHit{}
	needle := []byte(strings.ToLower(strings.TrimSpace(text)))
	if len(needle) == 0 {
		return hits
	}
	workers := runtime.NumCPU()
	if workers > 8 {
		workers = 8
	}
	jobs := make(chan SessionSummary)
	var mu sync.Mutex
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for s := range jobs {
				if h, ok := grepFile(s.Path, needle); ok {
					mu.Lock()
					hits[s.Path] = h
					mu.Unlock()
				}
			}
		}()
	}
	for _, s := range sessions {
		jobs <- s
	}
	close(jobs)
	wg.Wait()
	return hits
}

func grepFile(path string, needle []byte) (GrepHit, bool) {
	f, err := os.Open(path)
	if err != nil {
		return GrepHit{}, false
	}
	defer f.Close()
	hit := GrepHit{Path: path}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 64*1024*1024)
	for sc.Scan() {
		line := sc.Bytes()
		low := bytes.ToLower(line)
		i := bytes.Index(low, needle)
		if i < 0 {
			continue
		}
		hit.Count++
		if hit.Snippet == "" {
			lo, hi := i-12, i+len(needle)+95
			if lo < 0 {
				lo = 0
			}
			if hi > len(line) {
				hi = len(line)
			}
			if lo > 0 { // start on a word boundary, not mid-word
				if j := bytes.IndexByte(line[lo:i], ' '); j >= 0 {
					lo += j + 1
				}
			}
			hit.Snippet = truncate(cleanSnippet(string(line[lo:hi])), 140)
		}
	}
	return hit, hit.Count > 0
}

// grepDoneMsg carries the result of a background ":grep".
type grepDoneMsg struct {
	query string
	hits  map[string]GrepHit
}

func grepCmd(sessions []SessionSummary, query string) func() grepDoneMsg {
	return func() grepDoneMsg { return grepDoneMsg{query: query, hits: GrepSessions(sessions, query)} }
}

func grepStatus(query string, hits map[string]GrepHit) string {
	return fmt.Sprintf("grep %q: %d session(s)", query, len(hits))
}

// sortedHitPaths is used by tests for stable output.
func sortedHitPaths(h map[string]GrepHit) []string {
	var out []string
	for p := range h {
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}

// cleanSnippet turns a slice of a raw JSON transcript line into readable text:
// JSON punctuation becomes spaces and a partial leading word is dropped.
func cleanSnippet(s string) string {
	s = strings.Map(func(r rune) rune {
		switch r {
		case '{', '}', '[', ']', '"', '\\':
			return ' '
		}
		return r
	}, s)
	return strings.TrimSpace(strings.Join(strings.Fields(s), " "))
}
