package cli

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

// dashPageSize is how many archived sessions or notifications one read takes.
const dashPageSize = 50

const (
	archiveRestore = "restore"
	archiveDelete  = "delete"
)

type dashArchivePage struct {
	Sessions []dashSession
	Next     string
}

func (b httpDashBackend) Archived(ctx context.Context, project, cursor string) (dashArchivePage, error) {
	params := url.Values{"active": {"false"}, "limit": {strconv.Itoa(dashPageSize)}}
	if project != "" {
		params.Set("project", project)
	}
	if cursor != "" {
		params.Set("cursor", cursor)
	}
	var res struct {
		dashSessionListResponse
		NextCursor string `json:"nextCursor"`
	}
	if err := b.c.getJSON(ctx, apiPath("sessions", params), &res); err != nil {
		return dashArchivePage{}, err
	}
	page := dashArchivePage{Next: res.NextCursor}
	for _, s := range res.Sessions {
		page.Sessions = append(page.Sessions, dashSession{dashSessionDTO: s})
	}
	return page, nil
}

func (b httpDashBackend) Restore(ctx context.Context, sessionID string) error {
	_, err := b.c.postRestore(ctx, sessionID, restorePicks{})
	return err
}

// DeleteSession removes a session and its history for good, as `ao session
// delete --cleanup` does: the daemon refuses while its worktree has uncommitted
// changes, and artifact files stay.
func (b httpDashBackend) DeleteSession(ctx context.Context, sessionID string) error {
	path := apiPath("sessions/"+url.PathEscape(sessionID), url.Values{"keepArtifacts": {"true"}, "cleanup": {"true"}})
	return b.c.deleteJSON(ctx, path, &deleteSessionResponse{})
}

// dashArchiveView is the open list of archived sessions. It is read when it
// opens and as it is scrolled, never in the background.
type dashArchiveView struct {
	project  string
	sessions []dashSession
	next     string
	loaded   bool
	loading  bool
	err      error
	cursor   int
	confirm  string
	// read numbers the newest read, so a slower older one is dropped.
	read int
}

type (
	dashArchiveMsg struct {
		read   int
		cursor string
		page   dashArchivePage
		err    error
	}
	dashArchiveDoneMsg struct {
		action string
		id     string
		text   string
		err    error
	}
)

func (m dashModel) beginArchive() (tea.Model, tea.Cmd) {
	project := m.scope
	if projects := m.projects(); m.projectCursor > 0 && m.projectCursor <= len(projects) {
		project = projects[m.projectCursor-1].ID
	}
	m.archive = dashArchiveView{project: project, read: m.archive.read}
	m.mode = modeArchive
	m.flash = ""
	m.detailOpen = false
	cmd := m.fetchArchive("")
	return m, cmd
}

func (m *dashModel) fetchArchive(cursor string) tea.Cmd {
	m.archive.read++
	m.archive.loading = true
	backend, ctx, project, read := m.backend, m.ctx, m.archive.project, m.archive.read
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, dashFetchTimeout)
		defer cancel()
		page, err := backend.Archived(ctx, project, cursor)
		return dashArchiveMsg{read: read, cursor: cursor, page: page, err: err}
	}
}

func (m dashModel) applyArchive(msg dashArchiveMsg) (tea.Model, tea.Cmd) {
	if msg.read != m.archive.read {
		return m, nil
	}
	m.archive.loading, m.archive.loaded, m.archive.err = false, true, msg.err
	if msg.err != nil {
		return m, nil
	}
	if msg.cursor == "" {
		m.archive.sessions = nil
	}
	m.archive.sessions = append(slices.Clip(m.archive.sessions), msg.page.Sessions...)
	m.archive.next = msg.page.Next
	m.archive.cursor = clampInt(m.archive.cursor, 0, max(len(m.archive.sessions)-1, 0))
	return m, nil
}

func (m dashModel) archived() (dashSession, bool) {
	if m.archive.cursor >= len(m.archive.sessions) {
		return dashSession{}, false
	}
	return m.archive.sessions[m.archive.cursor], true
}

func (m dashModel) handleArchiveKey(keyName string) (tea.Model, tea.Cmd) {
	sess, ok := m.archived()
	if action := m.archive.confirm; action != "" {
		m.archive.confirm = ""
		if keyName != "y" && keyName != "Y" || !ok {
			m.setFlash("Nothing was changed", false)
			return m, nil
		}
		return m.runArchive(action, sess)
	}
	m.flash = ""
	to := m.archive.cursor
	switch keyName {
	case "esc", "q", "A":
		m.mode = modeBrowse
		m.archive.sessions = nil
		return m, nil
	case "j", "down":
		to++
	case "k", "up":
		to--
	case "pgdown", "ctrl+f":
		to += max(m.mainHeight()/2, 1)
	case "pgup", "ctrl+b":
		to -= max(m.mainHeight()/2, 1)
	case "g", "home":
		to = 0
	case "G", "end":
		to = len(m.archive.sessions)
	case "r":
		cmd := m.fetchArchive("")
		return m, cmd
	case "o", "enter":
		if ok {
			return m.openChat(sess.ID)
		}
	case "u", "x":
		next, blocked := m.actionBlocked()
		if blocked || !ok {
			return next, nil
		}
		m.archive.confirm = map[string]string{"u": archiveRestore, "x": archiveDelete}[keyName]
	}
	m.archive.cursor = clampInt(to, 0, max(len(m.archive.sessions)-1, 0))
	if m.archive.next != "" && !m.archive.loading && m.archive.cursor >= len(m.archive.sessions)-5 {
		cmd := m.fetchArchive(m.archive.next)
		return m, cmd
	}
	return m, nil
}

func (m dashModel) runArchive(action string, sess dashSession) (tea.Model, tea.Cmd) {
	m, blocked := m.actionBlocked()
	if blocked {
		return m, nil
	}
	m.busy = "Restoring…"
	if action == archiveDelete {
		m.busy = "Deleting…"
	}
	backend, ctx, id, label := m.backend, m.ctx, sess.ID, dashSessionTitle(sess)
	return m, func() tea.Msg {
		done := dashArchiveDoneMsg{action: action, id: id}
		if action == archiveDelete {
			ctx, cancel := context.WithTimeout(ctx, commandTimeout)
			defer cancel()
			done.text, done.err = "Deleted "+label, backend.DeleteSession(ctx, id)
			return done
		}
		done.text, done.err = "Restored "+label, backend.Restore(ctx, id)
		return done
	}
}

func (m dashModel) applyArchiveDone(msg dashArchiveDoneMsg) (tea.Model, tea.Cmd) {
	m.busy = ""
	if msg.err != nil {
		m.setFlash(msg.err.Error(), true)
		if errors.Is(msg.err, errDaemonUnavailable) || m.mode != modeArchive {
			return m, nil
		}
		cmd := m.fetchArchive("")
		return m, cmd
	}
	m.setFlash(msg.text, false)
	m.archive.sessions = slices.DeleteFunc(slices.Clone(m.archive.sessions), func(s dashSession) bool { return s.ID == msg.id })
	m.archive.cursor = clampInt(m.archive.cursor, 0, max(len(m.archive.sessions)-1, 0))
	if msg.action == archiveRestore && m.mode == modeArchive {
		m.mode = modeBrowse
		m.archive.sessions = nil
		m.focus = paneSessions
		m.selectedID = msg.id
	}
	cmd := m.startRefresh()
	return m, cmd
}

func (m dashModel) renderArchive(w, h int) []string {
	title := "Archived sessions"
	for _, p := range m.snap.Projects {
		if p.ID == m.archive.project {
			title += " in " + dashProjectName(p)
		}
	}
	lines := []string{dashBold.Render(fitText(title, w)), ""}
	sess, ok := m.archived()
	switch {
	case m.archive.confirm == archiveRestore && ok:
		return append(lines, dashBold.Render(fitText("Restore "+dashSessionTitle(sess)+"?", w)), "",
			"Its agent starts again where it stopped.")
	case m.archive.confirm == archiveDelete && ok:
		return append(lines, lipgloss.NewStyle().Foreground(dashColorFailure).Bold(true).Render(fitText("Delete "+dashSessionTitle(sess)+" ("+sess.ID+") for good?", w)), "",
			"The session, its history and its worktree are deleted. This cannot be undone.",
			dashMuted.Render(fitText("With uncommitted changes in the worktree, nothing is deleted.", w)),
			dashMuted.Render("Artifact files are kept."))
	case m.archive.err != nil && len(m.archive.sessions) == 0:
		return append(lines, dashErrorBlock("Could not read the archive: "+m.archive.err.Error(), w)...)
	case !m.archive.loaded:
		return append(lines, dashMuted.Render("Loading…"))
	case len(m.archive.sessions) == 0:
		return append(lines, dashMuted.Render("No archived sessions."))
	}
	names := map[string]string{}
	for _, p := range m.snap.Projects {
		names[p.ID] = dashProjectName(p)
	}
	metaW := clampInt(w/2, 0, 48)
	rowsH := max(h-len(lines)-1, 1)
	start := clampInt(m.archive.cursor-rowsH+1, 0, max(len(m.archive.sessions)-rowsH, 0))
	for i, s := range m.archive.sessions[start:min(start+rowsH, len(m.archive.sessions))] {
		cursor, style, quiet := "  ", dashPlain, dashMuted
		if start+i == m.archive.cursor {
			cursor, style, quiet = "› ", dashBold.Background(dashColorSelected), dashMuted.Background(dashColorSelected)
		}
		project := names[s.ProjectID]
		if project == "" {
			project = s.ProjectID
		}
		meta := fitText(project, max(metaW-26, 0)) + "  " + fitText(dashClean(s.Harness), 12) + "  " + fitText(strings.TrimSuffix(sessionAge(m.now(), s.UpdatedAt), " ago"), 7)
		lines = append(lines, style.Render(cursor+fitText(dashRowTitle(s), max(w-metaW-3, 8)))+quiet.Render(" "+fitText(meta, metaW)))
	}
	note := ""
	switch {
	case m.archive.loading:
		note = "Loading…"
	case m.archive.err != nil:
		note = "Could not read more: " + dashClean(m.archive.err.Error())
	case m.archive.next != "":
		note = fmt.Sprintf("%d shown, more below", len(m.archive.sessions))
	}
	return append(lines, dashMuted.Render(fitText(note, w)))
}
