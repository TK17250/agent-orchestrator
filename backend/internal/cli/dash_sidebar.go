package cli

import (
	"context"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
)

// dashSideRow is one sidebar line: a project, or a worker under an expanded one.
type dashSideRow struct {
	project int // as projectCursor
	session dashSession
}

func (m dashModel) sidebarRows() []dashSideRow {
	projects := m.projects()
	rows := make([]dashSideRow, 0, len(projects)+1)
	rows = append(rows, dashSideRow{})
	for i, p := range projects {
		rows = append(rows, dashSideRow{project: i + 1})
		if m.expanded(p.ID) {
			for _, s := range m.projectWorkers(p.ID) {
				rows = append(rows, dashSideRow{project: i + 1, session: s})
			}
		}
	}
	return rows
}

func (m dashModel) sidebarIndex(rows []dashSideRow) int {
	at := 0
	for i, r := range rows {
		if r.project != m.projectCursor {
			continue
		}
		if r.session.ID == "" {
			at = i
		}
		if r.session.ID == m.sidebarSession {
			return i
		}
	}
	return at
}

func (m dashModel) expanded(projectID string) bool {
	return slices.Contains(m.prefs.Expanded, projectID)
}

// projectWorkers lists a project's workers, newest first, under the filter.
func (m dashModel) projectWorkers(projectID string) []dashSession {
	query := strings.ToLower(strings.TrimSpace(m.filter.Value()))
	var out []dashSession
	for _, s := range m.snap.Sessions {
		if s.ProjectID == projectID && s.Kind != "orchestrator" && strings.Contains(dashSearchText(s), query) {
			out = append(out, s)
		}
	}
	slices.SortStableFunc(out, func(a, b dashSession) int { return b.CreatedAt.Compare(a.CreatedAt) })
	return out
}

// toggleProject shows or hides the workers of the project under the cursor.
func (m dashModel) toggleProject() dashModel {
	projects := m.projects()
	if m.projectCursor < 1 || m.projectCursor > len(projects) {
		m.setFlash("Move to a project to show its workers", false)
		return m
	}
	p := projects[m.projectCursor-1]
	if m.expanded(p.ID) {
		m.prefs.Expanded = slices.DeleteFunc(slices.Clone(m.prefs.Expanded), func(id string) bool { return id == p.ID })
		m.sidebarSession = ""
	} else {
		if len(m.projectWorkers(p.ID)) == 0 {
			m.setFlash(dashProjectName(p)+" has no active workers", false)
			return m
		}
		m.prefs.Expanded = append(slices.Clone(m.prefs.Expanded), p.ID)
	}
	m.savePrefs()
	return m
}

// projectOrchestrator is a project's newest orchestrator on the board.
func (m dashModel) projectOrchestrator(projectID string) (dashSession, bool) {
	var newest dashSession
	for _, s := range m.snap.Sessions {
		if s.ProjectID == projectID && s.Kind == "orchestrator" && !s.IsTerminated &&
			(newest.ID == "" || s.CreatedAt.After(newest.CreatedAt)) {
			newest = s
		}
	}
	return newest, newest.ID != ""
}

// beginOrchestratorChat opens the chat with the current project's
// orchestrator, starting one when none is running.
func (m dashModel) beginOrchestratorChat() (tea.Model, tea.Cmd) {
	project := m.spawnProject()
	if project == "" {
		m.setFlash("Select a project in the sidebar first", true)
		return m, nil
	}
	if orch, ok := m.projectOrchestrator(project); ok {
		return m.openChat(orch.ID)
	}
	m, blocked := m.actionBlocked()
	if blocked {
		return m, nil
	}
	m.busy = "Starting orchestrator…"
	backend, ctx := m.backend, m.ctx
	return m, func() tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, dashCreateTimeout)
		defer cancel()
		id, err := backend.StartOrchestrator(ctx, project)
		return dashChatStartedMsg{sessionID: id, err: err}
	}
}

// nextOrchestrator is where ctrl+o goes from the open chat: a worker's
// orchestrator, or from an orchestrator the next project's.
func (m dashModel) nextOrchestrator() (string, bool) {
	current, _ := m.chatSession()
	if current.Kind != "orchestrator" {
		orch, ok := m.projectOrchestrator(current.ProjectID)
		return orch.ID, ok
	}
	return m.orchestratorAfter(current)
}

// orchestratorAfter is the next project's orchestrator.
func (m dashModel) orchestratorAfter(current dashSession) (string, bool) {
	projects := m.projects()
	at := slices.IndexFunc(projects, func(p projectSummary) bool { return p.ID == current.ProjectID })
	for i := range projects {
		p := projects[(at+1+i)%len(projects)]
		if orch, ok := m.projectOrchestrator(p.ID); ok && orch.ID != current.ID {
			return orch.ID, true
		}
	}
	return "", false
}
