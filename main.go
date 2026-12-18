package main

import (
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

type viewState int

const (
	viewProjects viewState = iota
	viewContexts
	viewSessions
	viewQueries
)

// projectsLoadedMsg carries the result of a background ScanProjects call so
// the filesystem walk never blocks the render loop (spec 5.2).
type projectsLoadedMsg struct {
	contextKey string
	projects   []ProjectSummary
	err        error
}

// queriesLoadedMsg carries the result of a background ParseSessionQueries
// call so re-reading a (potentially large) session file never blocks the
// render loop (spec 5.2).
type queriesLoadedMsg struct {
	sessionID string
	queries   []QueryCost
	err       error
}

type model struct {
	config   AppConfig
	projects []ProjectSummary
	loading  bool
	loadErr  error

	activeView viewState
	cursor     int

	// width/height are the terminal size from tea.WindowSizeMsg (0 until the
	// first one arrives); offset is the index of the first visible table row.
	width, height int
	offset        int

	// sessionFilterProj is the index into projects that the Session View is
	// scoped to, or -1 for the global cross-project timeline (":sess").
	sessionFilterProj int

	filtering   bool
	filterQuery string

	inCommand    bool
	commandInput string

	// harnessFilter limits lists to one harness ("" = all); cycled with h.
	harnessFilter string

	// grepQuery/grepHits are the result of the last :grep (nil hits = none active).
	grepQuery   string
	grepHits    map[string]GrepHit
	grepRunning bool

	pickingNew    *newTarget // pending harness choice for "n" in the merged context
	confirmDelete *SessionSummary
	statusMsg     string

	queries          []QueryCost
	queriesLoading   bool
	queriesErr       error
	queriesSessionID string

	// sessionNames is the sessionID -> custom label overlay written by the
	// rename feature. It never touches the underlying .jsonl file.
	sessionNames    map[string]string
	renaming        bool
	renameInput     string
	renamingSession string
}

func initialModel(cfg AppConfig, sessionNames map[string]string) model {
	if sessionNames == nil {
		sessionNames = map[string]string{}
	}
	return model{
		config:            cfg,
		activeView:        viewSessions,
		sessionFilterProj: -1,
		loading:           true,
		sessionNames:      sessionNames,
	}
}

func (m model) Init() tea.Cmd {
	return loadProjectsCmd(m.config)
}

func loadProjectsCmd(cfg AppConfig) tea.Cmd {
	return func() tea.Msg {
		key := cfg.CurrentContext
		if cfg.IsAll() {
			projects, err := scanAll(cfg)
			return projectsLoadedMsg{contextKey: key, projects: projects, err: err}
		}
		projects, err := scanContext(cfg, key)
		flushSummaryCache()
		return projectsLoadedMsg{contextKey: key, projects: projects, err: err}
	}
}

// scanContext scans one configured context and tags each session with it.
func scanContext(cfg AppConfig, key string) ([]ProjectSummary, error) {
	ctx, ok := cfg.Contexts[key]
	if !ok {
		return nil, fmt.Errorf("unknown context %q", key)
	}
	h, err := HarnessFor(ctx)
	if err != nil {
		return nil, err
	}
	projects, err := h.Scan(ctx)
	for i := range projects {
		for j := range projects[i].Sessions {
			projects[i].Sessions[j].Context = key
		}
	}
	return projects, err
}

// scanAll merges every context into one project list grouped by directory.
// One failing context does not hide the others; the first error is reported.
func scanAll(cfg AppConfig) ([]ProjectSummary, error) {
	keys := make([]string, 0, len(cfg.Contexts))
	for k := range cfg.Contexts {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	type result struct {
		projects []ProjectSummary
		err      error
	}
	results := make([]result, len(keys))
	var wg sync.WaitGroup
	for i, k := range keys {
		wg.Add(1)
		go func(i int, k string) {
			defer wg.Done()
			results[i].projects, results[i].err = scanContext(cfg, k)
		}(i, k)
	}
	wg.Wait()
	flushSummaryCache()
	var sessions []SessionSummary
	var firstErr error
	for i, r := range results {
		if r.err != nil && firstErr == nil {
			firstErr = fmt.Errorf("%s: %w", keys[i], r.err)
		}
		for _, p := range r.projects {
			sessions = append(sessions, p.Sessions...)
		}
	}
	return GroupByCwd(sessions), firstErr
}

func loadQueriesCmd(sess SessionSummary, h Harness) tea.Cmd {
	return func() tea.Msg {
		queries, err := h.Queries(sess.Path)
		return queriesLoadedMsg{sessionID: sess.ID, queries: queries, err: err}
	}
}

// ------------------------------------------------------------------
// UPDATE
// ------------------------------------------------------------------

func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	next, cmd := m.update(msg)
	if nm, ok := next.(model); ok {
		nm.clampScroll()
		next = nm
	}
	return next, cmd
}

func (m model) update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		return m, nil

	case projectsLoadedMsg:
		if msg.contextKey != m.config.CurrentContext {
			return m, nil // stale response from a context we've since switched away from
		}
		m.loading = false
		m.loadErr = msg.err
		m.projects = msg.projects
		m.cursor = 0
		return m, nil

	case statusMsg:
		m.statusMsg = string(msg)
		return m, nil

	case grepDoneMsg:
		if msg.query != m.grepQuery {
			return m, nil // superseded by a newer :grep
		}
		m.grepRunning = false
		m.grepHits = msg.hits
		if m.grepHits == nil {
			m.grepHits = map[string]GrepHit{}
		}
		m.activeView = viewSessions
		m.sessionFilterProj = -1
		m.cursor, m.offset = 0, 0
		m.statusMsg = grepStatus(msg.query, msg.hits)
		return m, nil

	case queriesLoadedMsg:
		if msg.sessionID != m.queriesSessionID {
			return m, nil // stale response from a session we've since navigated away from
		}
		m.queriesLoading = false
		m.queriesErr = msg.err
		m.queries = msg.queries
		m.cursor = 0
		return m, nil

	case tea.KeyMsg:
		return m.handleKey(msg)
	}
	return m, nil
}

func (m model) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	// Delete confirmation modal takes over all input until answered.
	if m.confirmDelete != nil {
		switch msg.String() {
		case "y":
			target := *m.confirmDelete
			m.confirmDelete = nil
			if err := os.Remove(target.Path); err != nil {
				m.statusMsg = fmt.Sprintf("delete failed: %v", err)
			} else {
				m.statusMsg = fmt.Sprintf("deleted session %s", target.ID)
				m.removeSession(target.Path)
				if _, hadName := m.sessionNames[nameKey(target)]; hadName {
					delete(m.sessionNames, nameKey(target))
					_ = SaveSessionNames(m.sessionNames)
				}
			}
		default:
			m.confirmDelete = nil
			m.statusMsg = "delete cancelled"
		}
		return m, nil
	}

	if m.pickingNew != nil {
		return m.handlePickHarnessKey(msg)
	}

	if m.renaming {
		return m.handleRenameKey(msg)
	}

	if m.inCommand {
		return m.handleCommandKey(msg)
	}

	if m.filtering {
		return m.handleFilterKey(msg)
	}

	switch msg.String() {
	case "ctrl+c", "q":
		return m, tea.Quit

	case ":":
		m.inCommand = true
		m.commandInput = ""
		m.statusMsg = ""
		return m, nil

	case "/":
		m.filtering = true
		m.filterQuery = ""
		return m, nil

	case "esc":
		if m.filterQuery != "" {
			m.filterQuery = ""
			m.cursor = 0
			return m, nil
		}
		if m.grepHits != nil {
			m.grepHits, m.grepQuery = nil, ""
			m.cursor = 0
			m.statusMsg = "grep cleared"
			return m, nil
		}
		switch m.activeView {
		case viewQueries:
			m.activeView = viewSessions
			m.cursor = 0
		case viewSessions:
			m.activeView = viewProjects
			m.sessionFilterProj = -1
			m.cursor = 0
		}
		return m, nil

	case "up", "k":
		if m.cursor > 0 {
			m.cursor--
		}
		return m, nil

	case "down", "j":
		if max := m.rowCount() - 1; m.cursor < max {
			m.cursor++
		}
		return m, nil

	case "enter":
		return m.handleEnter()

	case "r":
		return m.handleResume()

	case "v":
		return m.handleViewLog()

	case "d":
		return m.handleDeletePrompt()

	case "s":
		return m.handleToggleSessions()

	case "h":
		if m.config.MultiHarness() {
			m.harnessFilter = nextHarness(m.harnessFilter, m.config.HarnessKinds())
			m.cursor = 0
			m.offset = 0
		}
		return m, nil

	case "n":
		return m.handleNewSession()

	case "R":
		return m.handleRenamePrompt()
	}
	return m, nil
}

func (m model) handleCommandKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "enter":
		cmd := strings.TrimSpace(m.commandInput)
		m.inCommand = false
		m.commandInput = ""
		if rest, ok := strings.CutPrefix(cmd, "grep "); ok && strings.TrimSpace(rest) != "" {
			return m.startGrep(strings.TrimSpace(rest))
		}
		if cmd == "grep" {
			m.grepHits, m.grepQuery = nil, ""
			m.statusMsg = "usage: :grep <text>  (searches all transcripts)"
			return m, nil
		}
		switch cmd {
		case "ctx":
			m.activeView = viewContexts
			m.cursor = 0
		case "proj":
			m.activeView = viewProjects
			m.cursor = 0
		case "sess":
			m.activeView = viewSessions
			m.sessionFilterProj = -1
			m.cursor = 0
		case "q":
			return m, tea.Quit
		default:
			m.statusMsg = fmt.Sprintf("unknown command: :%s", cmd)
		}
		return m, nil
	case "esc":
		m.inCommand = false
		m.commandInput = ""
		return m, nil
	case "backspace":
		if len(m.commandInput) > 0 {
			m.commandInput = m.commandInput[:len(m.commandInput)-1]
		}
		return m, nil
	default:
		m.commandInput += msg.String()
		return m, nil
	}
}

func (m model) handleRenameKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "enter":
		m.renaming = false
		label := strings.TrimSpace(m.renameInput)
		if m.sessionNames == nil {
			m.sessionNames = map[string]string{}
		}
		if label == "" {
			delete(m.sessionNames, m.renamingSession)
		} else {
			m.sessionNames[m.renamingSession] = label
		}
		if err := SaveSessionNames(m.sessionNames); err != nil {
			m.statusMsg = fmt.Sprintf("rename save failed: %v", err)
		} else {
			m.statusMsg = "renamed"
		}
		m.renamingSession = ""
		m.renameInput = ""
		return m, nil
	case "esc":
		m.renaming = false
		m.renamingSession = ""
		m.renameInput = ""
		return m, nil
	case "backspace":
		if len(m.renameInput) > 0 {
			m.renameInput = m.renameInput[:len(m.renameInput)-1]
		}
		return m, nil
	default:
		if len(msg.String()) == 1 {
			m.renameInput += msg.String()
		}
		return m, nil
	}
}

func (m model) handleFilterKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "enter", "esc":
		m.filtering = false
		m.cursor = 0
		return m, nil
	case "backspace":
		if len(m.filterQuery) > 0 {
			m.filterQuery = m.filterQuery[:len(m.filterQuery)-1]
		}
		return m, nil
	default:
		if len(msg.String()) == 1 {
			m.filterQuery += msg.String()
			m.cursor = 0
		}
		return m, nil
	}
}

func (m model) handleEnter() (tea.Model, tea.Cmd) {
	switch m.activeView {
	case viewContexts:
		keys := m.contextKeys()
		if m.cursor >= len(keys) {
			return m, nil
		}
		chosen := keys[m.cursor]
		m.activeView = viewProjects
		m.cursor = 0
		if chosen == m.config.CurrentContext {
			// Already on this context - just return to the Project View,
			// same as any other selection, without a redundant rescan.
			return m, nil
		}
		m.config.CurrentContext = chosen
		m.loading = true
		m.projects = nil
		m.statusMsg = fmt.Sprintf("switched context to %s", chosen)
		return m, loadProjectsCmd(m.config)

	case viewProjects:
		rows := m.visibleProjects()
		if m.cursor >= len(rows) {
			return m, nil
		}
		m.sessionFilterProj = m.projectIndex(rows[m.cursor])
		m.activeView = viewSessions
		m.cursor = 0
		m.filterQuery = ""

	case viewSessions:
		sessions := m.visibleSessions()
		if m.cursor >= len(sessions) {
			return m, nil
		}
		sess := sessions[m.cursor]
		m.queriesSessionID = sess.ID
		m.queriesLoading = true
		m.queriesErr = nil
		m.queries = nil
		m.activeView = viewQueries
		m.cursor = 0
		h, err := HarnessFor(m.config.ContextFor(sess))
		if err != nil {
			m.statusMsg = err.Error()
			return m, nil
		}
		return m, loadQueriesCmd(sess, h)
	}
	return m, nil
}

// buildResumeCmd resolves the real binary to exec for resuming a session and
// constructs the command. Split out from handleResume so the binary
// resolution / env / cwd logic is unit-testable without going through
// bubbletea's ExecProcess runtime plumbing (which only actually spawns the
// process inside the Program's own event loop, not in any Cmd closure a test
// could call directly).
//
// ctx.Alias is often a shell alias/function (e.g. zsh's
// `alias claude-work='CLAUDE_CONFIG_DIR=... command claude'`), not a real
// executable - exec.Command bypasses the shell entirely, so it can never
// resolve one. Try it as a literal binary first (covers setups where it
// really is one), then fall back to the real "claude" binary with
// CLAUDE_CONFIG_DIR set via ResolvedEnv, which is what the alias would have
// done anyway.
func buildResumeCmd(ctx ContextConfig, sess SessionSummary) (*exec.Cmd, error) {
	return buildClaudeCmd(ctx, sess.Cwd, "--resume", sess.ID)
}

// buildNewSessionCmd starts a fresh claude session for the context, in dir
// (or c9s's own working directory when dir is empty).
func buildNewSessionCmd(ctx ContextConfig, dir string) (*exec.Cmd, error) {
	return buildClaudeCmd(ctx, dir)
}

func buildClaudeCmd(ctx ContextConfig, dir string, args ...string) (*exec.Cmd, error) {
	bin, lookErr := exec.LookPath(ctx.Alias)
	if lookErr != nil {
		bin, lookErr = exec.LookPath("claude")
	}
	if lookErr != nil {
		return nil, fmt.Errorf("neither %q nor \"claude\" found on PATH", ctx.Alias)
	}

	c := exec.Command(bin, args...)
	c.Env = append(os.Environ(), ctx.ResolvedEnv()...)
	if dir != "" {
		c.Dir = dir
	}
	return c, nil
}

// handleNewSession starts a new claude session in the selected project's
// directory (Project View) or the selected session's directory (Session View).
// handleToggleSessions flips between the Project View and the all-projects
// Session View (newest first, per AllSessions).
func (m model) handleToggleSessions() (tea.Model, tea.Cmd) {
	switch m.activeView {
	case viewProjects:
		m.activeView = viewSessions
	case viewSessions:
		m.activeView = viewProjects
	default:
		return m, nil
	}
	m.sessionFilterProj = -1
	m.filterQuery = ""
	m.cursor = 0
	return m, nil
}

func (m model) handleNewSession() (tea.Model, tea.Cmd) {
	var dir string
	var ref SessionSummary // the row's newest session, to pick its harness/context
	switch m.activeView {
	case viewProjects:
		projects := m.visibleProjects()
		if m.cursor >= len(projects) {
			return m, nil
		}
		dir = projects[m.cursor].Cwd
		if len(projects[m.cursor].Sessions) > 0 {
			ref = projects[m.cursor].Sessions[0]
		}
	case viewSessions:
		sessions := m.visibleSessions()
		if m.cursor >= len(sessions) {
			return m, nil
		}
		dir = sessions[m.cursor].Cwd
		ref = sessions[m.cursor]
	default:
		return m, nil
	}
	if m.config.IsAll() {
		// In the merged context the user chooses which agent to start.
		m.pickingNew = &newTarget{dir: dir, ref: ref}
		return m, nil
	}
	return m.launchNew(m.config.ContextFor(ref), dir)
}

// newTarget is a pending "n" in the merged context, waiting for a harness choice.
type newTarget struct {
	dir string
	ref SessionSummary
}

// harnessKeys maps the picker's single keys to harness kinds.
var harnessKeys = map[string]string{"c": "claude", "p": "pi", "x": "codex"}

// contextForHarness finds the context to start a new session of kind in:
// the reference session's own context if it matches, else the first (by key)
// context using that harness.
func (m model) contextForHarness(kind string, ref SessionSummary) (ContextConfig, bool) {
	if ctx, ok := m.config.Contexts[ref.Context]; ok && (ctx.Harness == kind || (ctx.Harness == "" && kind == DefaultHarness)) {
		return ctx, true
	}
	for _, k := range m.contextKeys() {
		ctx, ok := m.config.Contexts[k]
		if ok && (ctx.Harness == kind || (ctx.Harness == "" && kind == DefaultHarness)) {
			return ctx, true
		}
	}
	return ContextConfig{}, false
}

func (m model) handlePickHarnessKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	t := *m.pickingNew
	kind := ""
	switch k := msg.String(); k {
	case "esc":
		m.pickingNew = nil
		m.statusMsg = "new session cancelled"
		return m, nil
	case "enter":
		kind = harnessOf(t.ref)
	default:
		kind = harnessKeys[k]
	}
	ctx, ok := m.contextForHarness(kind, t.ref)
	if kind == "" || !ok {
		return m, nil // not a configured harness: keep asking
	}
	m.pickingNew = nil
	return m.launchNew(ctx, t.dir)
}

func (m model) launchNew(ctx ContextConfig, dir string) (tea.Model, tea.Cmd) {
	h, err := HarnessFor(ctx)
	if err != nil {
		return m, func() tea.Msg { return statusMsg("new session failed: " + err.Error()) }
	}
	c, err := h.NewCmd(ctx, dir)
	if err != nil {
		return m, func() tea.Msg {
			return statusMsg("new session failed: " + err.Error())
		}
	}

	return m, tea.ExecProcess(c, func(err error) tea.Msg {
		if err != nil {
			return statusMsg(fmt.Sprintf("new session exited with error: %v", err))
		}
		return statusMsg("new session ended")
	})
}

func (m model) handleResume() (tea.Model, tea.Cmd) {
	if m.activeView != viewSessions {
		return m, nil
	}
	sessions := m.visibleSessions()
	if m.cursor >= len(sessions) {
		return m, nil
	}
	sess := sessions[m.cursor]
	ctx := m.config.ContextFor(sess)

	h, err := HarnessFor(ctx)
	if err != nil {
		return m, func() tea.Msg { return statusMsg("resume failed: " + err.Error()) }
	}
	c, err := h.ResumeCmd(ctx, sess)
	if err != nil {
		return m, func() tea.Msg {
			return statusMsg("resume failed: " + err.Error())
		}
	}

	return m, tea.ExecProcess(c, func(err error) tea.Msg {
		if err != nil {
			return statusMsg(fmt.Sprintf("resume exited with error: %v", err))
		}
		return statusMsg("resumed session " + sess.ID)
	})
}

func (m model) handleRenamePrompt() (tea.Model, tea.Cmd) {
	if m.activeView != viewSessions {
		return m, nil
	}
	sessions := m.visibleSessions()
	if m.cursor >= len(sessions) {
		return m, nil
	}
	sess := sessions[m.cursor]
	m.renaming = true
	m.renamingSession = nameKey(sess)
	m.renameInput = m.sessionNames[nameKey(sess)]
	return m, nil
}

func (m model) handleViewLog() (tea.Model, tea.Cmd) {
	if m.activeView != viewSessions {
		return m, nil
	}
	sessions := m.visibleSessions()
	if m.cursor >= len(sessions) {
		return m, nil
	}
	path := sessions[m.cursor].Path

	editor := os.Getenv("EDITOR")
	if editor == "" {
		editor = "vim"
		if _, err := exec.LookPath("vim"); err != nil {
			editor = "nano"
		}
	}

	c := exec.Command(editor, path)
	return m, tea.ExecProcess(c, func(err error) tea.Msg {
		if err != nil {
			return statusMsg(fmt.Sprintf("$EDITOR exited with error: %v", err))
		}
		return statusMsg("")
	})
}

func (m model) handleDeletePrompt() (tea.Model, tea.Cmd) {
	if m.activeView != viewSessions {
		return m, nil
	}
	sessions := m.visibleSessions()
	if m.cursor >= len(sessions) {
		return m, nil
	}
	sess := sessions[m.cursor]
	m.confirmDelete = &sess
	return m, nil
}

// statusMsg is a plain string wrapped as a tea.Msg so it can flow back
// through the Update loop after an ExecProcess handoff completes.
type statusMsg string

func (m *model) removeSession(path string) {
	for pi := range m.projects {
		for si, s := range m.projects[pi].Sessions {
			if s.Path == path {
				m.projects[pi].TotalCost -= s.CostUSD
				m.projects[pi].TotalTokens -= s.Tokens
				m.projects[pi].Sessions = append(m.projects[pi].Sessions[:si], m.projects[pi].Sessions[si+1:]...)
				return
			}
		}
	}
}

// ------------------------------------------------------------------
// Helpers: filtering, indexing, row counts
// ------------------------------------------------------------------

func (m model) contextKeys() []string {
	keys := make([]string, 0, len(m.config.Contexts)+1)
	for k := range m.config.Contexts {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if _, real := m.config.Contexts[AllContext]; !real && m.config.MultiHarness() {
		keys = append([]string{AllContext}, keys...)
	}
	return keys
}

func (m model) visibleProjects() []ProjectSummary {
	if m.filterQuery == "" && m.harnessFilter == "" {
		return m.projects
	}
	var out []ProjectSummary
	for _, p := range m.projects {
		if m.harnessFilter != "" && !projectHasHarness(p, m.harnessFilter) {
			continue
		}
		if m.filterQuery == "" || m.projectMatches(p, m.filterQuery) {
			out = append(out, p)
		}
	}
	return out
}

func projectHasHarness(p ProjectSummary, kind string) bool {
	for _, s := range p.Sessions {
		if s.Harness == kind || (s.Harness == "" && kind == DefaultHarness) {
			return true
		}
	}
	return false
}

// nextHarness cycles "" -> kinds[0] -> kinds[1] -> ... -> "".
func nextHarness(cur string, kinds []string) string {
	if cur == "" {
		if len(kinds) > 0 {
			return kinds[0]
		}
		return ""
	}
	for i, k := range kinds {
		if k == cur {
			if i+1 < len(kinds) {
				return kinds[i+1]
			}
			return ""
		}
	}
	return ""
}

func (m model) projectIndex(target ProjectSummary) int {
	for i, p := range m.projects {
		if p.DirName == target.DirName {
			return i
		}
	}
	return -1
}

func (m model) visibleSessions() []SessionSummary {
	var base []SessionSummary
	if m.sessionFilterProj >= 0 && m.sessionFilterProj < len(m.projects) {
		base = m.projects[m.sessionFilterProj].Sessions
	} else {
		base = AllSessions(m.projects)
	}
	if m.filterQuery == "" && m.harnessFilter == "" && m.grepHits == nil {
		return base
	}
	var out []SessionSummary
	for _, s := range base {
		if m.harnessFilter != "" && harnessOf(s) != m.harnessFilter {
			continue
		}
		if m.grepHits != nil {
			if _, ok := m.grepHits[s.Path]; !ok {
				continue
			}
		}
		if m.filterQuery != "" && !m.sessionMatches(s, m.filterQuery) {
			continue
		}
		out = append(out, s)
	}
	return out
}

// nameKey is the key of a session's c9s-only label in session-names.yaml.
// Claude Code sessions keep their bare session ID (so labels written before
// multi-harness support still apply); other harnesses are prefixed with the
// harness so IDs from different agents can never collide.
func nameKey(s SessionSummary) string {
	if s.Harness == "" || s.Harness == "claude" {
		return s.ID
	}
	return s.Harness + ":" + s.ID
}

func (m model) sessionName(s SessionSummary) string {
	if custom := m.sessionNames[nameKey(s)]; custom != "" {
		return custom
	}
	return s.Title()
}

func (m model) rowCount() int {
	switch m.activeView {
	case viewContexts:
		return len(m.contextKeys())
	case viewSessions:
		return len(m.visibleSessions())
	case viewQueries:
		return len(m.queries)
	default:
		return len(m.visibleProjects())
	}
}

// ------------------------------------------------------------------
// VIEW
// ------------------------------------------------------------------

var (
	headerStyle = lipgloss.NewStyle().Background(lipgloss.Color("#24292e")).Foreground(lipgloss.Color("#e1e4e8")).Padding(0, 1)
	accentText  = lipgloss.NewStyle().Foreground(lipgloss.Color("#f97583")).Bold(true)
	selectStyle = lipgloss.NewStyle().Background(lipgloss.Color("#0366d6")).Foreground(lipgloss.Color("#ffffff")).Bold(true)
	footerStyle = lipgloss.NewStyle().Background(lipgloss.Color("#1f2428")).Foreground(lipgloss.Color("#6a737d"))
	dimStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("#6a737d"))
	errorStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("#f85149")).Bold(true)
)

func formatTokens(n int64) string {
	s := fmt.Sprintf("%d", n)
	var out []byte
	for i, c := range []byte(s) {
		if i != 0 && (len(s)-i)%3 == 0 {
			out = append(out, ',')
		}
		out = append(out, c)
	}
	return string(out)
}

// nowFunc is the clock; tests pin it so relative times and month totals are stable.
var nowFunc = time.Now

func relTime(t time.Time) string {
	if t.IsZero() {
		return "unknown"
	}
	d := nowFunc().Sub(t)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return agoUnit(int(d.Minutes()), "min")
	case d < 24*time.Hour:
		return agoUnit(int(d.Hours()), "hour")
	default:
		return agoUnit(int(d.Hours()/24), "day")
	}
}

// programOptions are the bubbletea options c9s always runs with. The alternate
// screen is what lets c9s hand the terminal to claude (resume / new session)
// and come back to a clean repaint instead of re-printing below its output.
func programOptions() []tea.ProgramOption {
	return []tea.ProgramOption{tea.WithAltScreen()}
}

func main() {
	cfg, err := LoadConfig()
	if err != nil {
		fmt.Fprintf(os.Stderr, "c9s: %v (continuing with defaults)\n", err)
	}
	if p := defaultCachePath(); p != "" {
		enableSummaryCache(p)
	}
	sessionNames, err := LoadSessionNames()
	if err != nil {
		fmt.Fprintf(os.Stderr, "c9s: %v (continuing without saved session names)\n", err)
	}

	p := tea.NewProgram(initialModel(cfg, sessionNames), programOptions()...)
	if _, err := p.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "c9s: fatal: %v\n", err)
		os.Exit(1)
	}
}

// startGrep searches every session of the current context (all harnesses in
// "all") in the background and then shows only the matching sessions.
func (m model) startGrep(query string) (tea.Model, tea.Cmd) {
	sessions := AllSessions(m.projects)
	m.grepQuery = query
	m.grepRunning = true
	m.grepHits = nil
	m.statusMsg = fmt.Sprintf("grepping %d sessions for %q...", len(sessions), query)
	run := grepCmd(sessions, query)
	return m, func() tea.Msg { return run() }
}

// agoUnit formats "1 hour ago" / "2 hours ago" ("min" pluralises to "mins").
func agoUnit(n int, unit string) string {
	if n == 1 {
		return fmt.Sprintf("1 %s ago", unit)
	}
	return fmt.Sprintf("%d %ss ago", n, unit)
}
