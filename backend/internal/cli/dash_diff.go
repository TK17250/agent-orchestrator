package cli

import (
	"cmp"
	"context"
	"fmt"
	"net/url"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

const (
	dashDiffAll         = "combined"
	dashDiffUncommitted = "uncommitted"
	dashDiffContext     = 3
)

type dashDiffFile struct {
	Path         string `json:"path"`
	PreviousPath string `json:"previousPath"`
	Status       string `json:"status"`
	Additions    int    `json:"additions"`
	Deletions    int    `json:"deletions"`
	Binary       bool   `json:"binary"`
}

// dashChangeList is the files a session changed, by scope.
type dashChangeList struct {
	All         []dashDiffFile
	Uncommitted []dashDiffFile
	// Base is the branch the changes are compared with.
	Base string
}

// dashPatch is one file's diff.
type dashPatch struct {
	Text      string
	Truncated bool
	// Problem is why the daemon left the file out.
	Problem string
}

func (b httpDashBackend) Changes(ctx context.Context, sessionID string) (dashChangeList, error) {
	var res struct {
		CompareBaseRef string         `json:"compareBaseRef"`
		CompareMode    string         `json:"compareMode"`
		Files          []dashDiffFile `json:"files"`
		Sections       struct {
			Uncommitted []dashDiffFile `json:"uncommitted"`
		} `json:"sections"`
	}
	if err := b.c.getJSON(ctx, "sessions/"+url.PathEscape(sessionID)+"/workspace/manifest", &res); err != nil {
		return dashChangeList{}, err
	}
	changed := slices.DeleteFunc(res.Files, func(f dashDiffFile) bool { return f.Status == "" || f.Status == "unmodified" })
	list := dashChangeList{All: changed, Uncommitted: res.Sections.Uncommitted}
	if res.CompareMode != "head_fallback" {
		list.Base = dashShortRef(res.CompareBaseRef)
	}
	return list, nil
}

func (b httpDashBackend) Patch(ctx context.Context, sessionID, scope string, file dashDiffFile) (dashPatch, error) {
	body := struct {
		Scope        string   `json:"scope"`
		Paths        []string `json:"paths"`
		ContextLines int      `json:"contextLines"`
	}{scope, []string{file.Path}, dashDiffContext}
	var res struct {
		Groups []struct {
			Patch     string `json:"patch"`
			Truncated bool   `json:"truncated"`
			Deferred  []struct {
				Reason string `json:"reason"`
			} `json:"deferred"`
			Errors []struct {
				Message string `json:"message"`
			} `json:"errors"`
		} `json:"groups"`
	}
	if err := b.c.postJSON(ctx, "sessions/"+url.PathEscape(sessionID)+"/workspace/diffs", body, &res); err != nil {
		return dashPatch{}, err
	}
	var out dashPatch
	for _, g := range res.Groups {
		out.Text += g.Patch
		out.Truncated = out.Truncated || g.Truncated
		for _, d := range g.Deferred {
			out.Problem = "This file is not shown: " + dashSentence(d.Reason)
		}
		for _, e := range g.Errors {
			out.Problem = e.Message
		}
	}
	return out, nil
}

// dashDiffView is the open changes view: the list of files, or one file's diff.
type dashDiffView struct {
	sessionID string
	from      dashMode
	list      dashChangeList
	loaded    bool
	loading   bool
	err       error
	scope     string
	cursor    int

	// open is the file whose diff is shown.
	open    *dashDiffFile
	patch   dashPatch
	reading bool
	scroll  int
	rows    []string
	rowsW   int
}

type (
	dashChangesMsg struct {
		sessionID string
		list      dashChangeList
		err       error
	}
	dashPatchMsg struct {
		sessionID string
		scope     string
		path      string
		patch     dashPatch
		err       error
	}
)

func (m dashModel) beginDiff(sessionID string) (tea.Model, tea.Cmd) {
	if sessionID == "" {
		m.setFlash("Select a session first", true)
		return m, nil
	}
	if s, ok := m.sessionByID(sessionID); ok && s.Kind == "orchestrator" {
		m.setFlash("Orchestrators coordinate workers and change no files", false)
		return m, nil
	}
	m.diff = dashDiffView{sessionID: sessionID, from: m.mode, scope: dashDiffAll}
	m.mode = modeDiff
	m.flash = ""
	cmd := m.fetchChanges()
	return m, cmd
}

func (m *dashModel) fetchChanges() tea.Cmd {
	if m.diff.loading {
		return nil
	}
	m.diff.loading = true
	backend, ctx, id := m.backend, m.ctx, m.diff.sessionID
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, dashFetchTimeout)
		defer cancel()
		list, err := backend.Changes(ctx, id)
		return dashChangesMsg{sessionID: id, list: list, err: err}
	}
}

func (m dashModel) applyChanges(msg dashChangesMsg) (tea.Model, tea.Cmd) {
	if msg.sessionID != m.diff.sessionID {
		return m, nil
	}
	m.diff.loading, m.diff.loaded, m.diff.err = false, true, msg.err
	if msg.err == nil {
		m.diff.list = msg.list
		m.diff.cursor = clampInt(m.diff.cursor, 0, max(len(m.diffFiles())-1, 0))
	}
	return m, nil
}

func (m dashModel) diffFiles() []dashDiffFile {
	if m.diff.scope == dashDiffUncommitted {
		return m.diff.list.Uncommitted
	}
	return m.diff.list.All
}

func (m dashModel) openPatch() (tea.Model, tea.Cmd) {
	files := m.diffFiles()
	if m.diff.cursor >= len(files) {
		return m, nil
	}
	file := files[m.diff.cursor]
	m.diff.open, m.diff.patch, m.diff.rows = &file, dashPatch{}, nil
	m.diff.reading, m.diff.scroll = true, 0
	backend, ctx, id, scope := m.backend, m.ctx, m.diff.sessionID, m.diff.scope
	return m, func() tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, commandTimeout)
		defer cancel()
		patch, err := backend.Patch(ctx, id, scope, file)
		return dashPatchMsg{sessionID: id, scope: scope, path: file.Path, patch: patch, err: err}
	}
}

func (m dashModel) applyPatch(msg dashPatchMsg) (tea.Model, tea.Cmd) {
	d := &m.diff
	if msg.sessionID != d.sessionID || msg.scope != d.scope || d.open == nil || d.open.Path != msg.path {
		return m, nil
	}
	d.reading, d.patch = false, msg.patch
	if msg.err != nil {
		d.patch = dashPatch{Problem: msg.err.Error()}
	}
	m.layoutPatch()
	return m, nil
}

// layoutPatch wraps the open diff to the window once, so scrolling only slices.
func (m *dashModel) layoutPatch() {
	w := m.mainWidth()
	if m.diff.open == nil || m.diff.reading || m.diff.rowsW == w && m.diff.rows != nil {
		return
	}
	add, del := lipgloss.NewStyle().Foreground(dashColorReady), lipgloss.NewStyle().Foreground(dashColorFailure)
	lines := strings.Split(strings.TrimSuffix(m.diff.patch.Text, "\n"), "\n")
	// The title names the file, so the lines before its first change only repeat it.
	if at := slices.IndexFunc(lines, func(l string) bool { return strings.HasPrefix(l, "@@") }); at > 0 {
		lines = lines[at:]
	}
	rows := make([]string, 0, len(lines)+2)
	for i, line := range lines {
		style := dashPlain
		switch {
		case strings.HasPrefix(line, "@@"):
			style = dashMuted
			if i > 0 {
				rows = append(rows, "")
			}
		case strings.HasPrefix(line, "+"):
			style = add
		case strings.HasPrefix(line, "-"):
			style = del
		}
		for _, part := range dashWrapBlock(line, w, "") {
			rows = append(rows, style.Render(part))
		}
	}
	if m.diff.patch.Truncated {
		rows = append(rows, "", dashMuted.Render(fitText("The rest of this diff is too long to show.", w)))
	}
	if problem := dashClean(m.diff.patch.Problem); problem != "" {
		rows = append(rows, dashErrorBlock(problem, w)...)
	}
	m.diff.rows, m.diff.rowsW = rows, w
	m.diff.scroll = clampInt(m.diff.scroll, 0, m.diffMaxScroll())
}

func (m dashModel) diffHeight() int { return max(m.mainHeight()-2, 1) }

func (m dashModel) diffMaxScroll() int { return max(len(m.diff.rows)-m.diffHeight(), 0) }

func (m dashModel) handleDiffKey(keyName string) (tea.Model, tea.Cmd) {
	m.flash = ""
	if m.diff.open != nil {
		return m.handlePatchKey(keyName)
	}
	last := max(len(m.diffFiles())-1, 0)
	switch keyName {
	case "esc", "q", "d":
		return m.closeDiff()
	case "j", "down":
		m.diff.cursor = min(m.diff.cursor+1, last)
	case "k", "up":
		m.diff.cursor = max(m.diff.cursor-1, 0)
	case "pgdown", "ctrl+f":
		m.diff.cursor = min(m.diff.cursor+m.diffHeight()/2, last)
	case "pgup", "ctrl+b":
		m.diff.cursor = max(m.diff.cursor-m.diffHeight()/2, 0)
	case "g", "home":
		m.diff.cursor = 0
	case "G", "end":
		m.diff.cursor = last
	case "tab":
		m.diff.scope, m.diff.cursor = map[string]string{dashDiffAll: dashDiffUncommitted, dashDiffUncommitted: dashDiffAll}[m.diff.scope], 0
	case "r":
		cmd := m.fetchChanges()
		return m, cmd
	case "enter":
		return m.openPatch()
	}
	return m, nil
}

func (m dashModel) closeDiff() (tea.Model, tea.Cmd) {
	from, id := m.diff.from, m.diff.sessionID
	m.diff = dashDiffView{}
	if from == modeGit {
		fromChat := m.git.fromChat
		next, cmd := m.beginGit(id)
		if opened, ok := next.(dashModel); ok {
			opened.git.fromChat = fromChat
			next = opened
		}
		return next, cmd
	}
	m.mode = modeBrowse
	return m, nil
}

func (m dashModel) handlePatchKey(keyName string) (tea.Model, tea.Cmd) {
	half := max(m.diffHeight()/2, 1)
	scroll := func(to int) { m.diff.scroll = clampInt(to, 0, m.diffMaxScroll()) }
	switch keyName {
	case "esc", "q":
		m.diff.open, m.diff.rows = nil, nil
	case "j", "down":
		scroll(m.diff.scroll + 1)
	case "k", "up":
		scroll(m.diff.scroll - 1)
	case "pgdown", "ctrl+f", "space":
		scroll(m.diff.scroll + half)
	case "pgup", "ctrl+b":
		scroll(m.diff.scroll - half)
	case "g", "home":
		scroll(0)
	case "G", "end":
		scroll(len(m.diff.rows))
	case "l", "right", "h", "left":
		step := 1
		if keyName == "h" || keyName == "left" {
			step = -1
		}
		if next := m.diff.cursor + step; next >= 0 && next < len(m.diffFiles()) {
			m.diff.cursor = next
			return m.openPatch()
		}
	case "r":
		return m.openPatch()
	}
	return m, nil
}

func dashCounts(f dashDiffFile) string {
	if f.Binary {
		return "binary"
	}
	return fmt.Sprintf("+%d -%d", f.Additions, f.Deletions)
}

func (m dashModel) renderDiff(w, h int) []string {
	title := m.diff.sessionID
	if s, ok := m.sessionByID(m.diff.sessionID); ok {
		title = dashSessionTitle(s)
	}
	files := m.diffFiles()
	if f := m.diff.open; f != nil {
		name := dashClean(f.Path)
		if f.PreviousPath != "" && f.PreviousPath != f.Path {
			name = dashClean(f.PreviousPath) + " → " + name
		}
		right := dashCounts(*f) + fmt.Sprintf("   %d of %d", m.diff.cursor+1, len(files))
		head := dashBold.Render(fitText(name, max(w-len(right)-2, 1))) + "  " + dashMuted.Render(right)
		lines := []string{fitLine(head, w), ""}
		switch {
		case m.diff.reading:
			return append(lines, dashMuted.Render("Loading…"))
		case len(m.diff.rows) == 0 || strings.TrimSpace(m.diff.patch.Text) == "" && m.diff.patch.Problem == "":
			return append(lines, dashMuted.Render("There is no text to show for this file."))
		}
		start := clampInt(m.diff.scroll, 0, m.diffMaxScroll())
		return append(lines, m.diff.rows[start:min(start+max(h-2, 1), len(m.diff.rows))]...)
	}

	scope := "All changes"
	if m.diff.list.Base != "" {
		scope += " against " + dashClean(m.diff.list.Base)
	}
	if m.diff.scope == dashDiffUncommitted {
		scope = "Uncommitted changes"
	}
	added, deleted := 0, 0
	for _, f := range files {
		added, deleted = added+f.Additions, deleted+f.Deletions
	}
	lines := []string{dashBold.Render(fitText("Changes in "+dashClean(title), w))}
	switch {
	case m.diff.err != nil:
		return append(append(lines, ""), dashErrorBlock("Could not read the changes: "+m.diff.err.Error(), w)...)
	case !m.diff.loaded:
		return append(lines, "", dashMuted.Render("Loading…"))
	}
	lines = append(lines, dashMuted.Render(fitText(fmt.Sprintf("%s   %d file%s   +%d -%d", scope, len(files), pluralS(len(files)), added, deleted), w)), "")
	if len(files) == 0 {
		return append(lines, dashMuted.Render("No changed files."))
	}
	rowsH := max(h-len(lines), 1)
	// Only the rows on screen are drawn: a branch can change thousands of files.
	start := clampInt(m.diff.cursor-rowsH+1, 0, max(len(files)-rowsH, 0))
	for i, f := range files[start:min(start+rowsH, len(files))] {
		cursor, style, quiet := "  ", dashPlain, dashMuted
		if start+i == m.diff.cursor {
			cursor, style, quiet = "› ", dashBold.Background(dashColorSelected), dashMuted.Background(dashColorSelected)
		}
		counts := dashCounts(f)
		lines = append(lines, style.Render(cursor+fitText(dashClean(f.Path), max(w-30, 8)))+
			quiet.Render(" "+fitText(cmp.Or(dashSentence(f.Status), "Changed"), 11)+" "+fitText(counts, 15)))
	}
	return lines
}
