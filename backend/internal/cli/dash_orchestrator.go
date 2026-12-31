package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

const (
	dashOverviewRows    = 40
	dashOverviewReports = 6
	dashOverviewReply   = 4
	// How long the overview waits between reads when something changed, and
	// when nothing did.
	dashOverviewGap           = time.Second
	dashOverviewGapSaving     = 6 * time.Second
	dashOverviewGapBackground = 15 * time.Second
	dashOverviewIdle          = 30 * time.Second
)

// dashOverview is what the orchestrator view reads beyond the session list.
type dashOverview struct {
	SessionID string
	Doing     string
	Asks      []string
	Reply     string
	Reports   []dashReport
	Problems  []string
}

// Overview reads an orchestrator's chat and its project's worker reports.
func (b httpDashBackend) Overview(ctx context.Context, orch dashSession) (dashOverview, error) {
	out := dashOverview{SessionID: orch.ID}
	conv, err := b.conversation(ctx, orch.ID, dashOverviewRows)
	switch {
	case errors.Is(err, errDaemonUnavailable):
		return out, err
	case err != nil:
		out.Problems = append(out.Problems, "its chat: "+err.Error())
	}
	for _, e := range conv.Entries {
		switch {
		case e.Kind == "activity" && e.Status == "running":
			out.Doing, _ = dashActivityLine(e)
		case e.Kind == "activity" && e.Status == "pending" && (e.ActivityKind == "approval" || e.ActivityKind == "user_input"):
			label := "Asks: "
			if e.ActivityKind == "approval" {
				label = "Needs approval: "
			}
			out.Asks = append(out.Asks, label+dashClean(cmp.Or(e.Detail.Message, e.Summary)))
		case e.Kind == "message" && e.Role == "assistant" && strings.TrimSpace(e.Text) != "":
			out.Reply = e.Text
		}
	}
	var reports dashReportListResponse
	if err := b.c.getJSON(ctx, apiPath("reports", url.Values{"projectId": {orch.ProjectID}}), &reports); err != nil {
		if errors.Is(err, errDaemonUnavailable) {
			return out, err
		}
		out.Problems = append(out.Problems, "reports: "+err.Error())
	}
	slices.SortStableFunc(reports.Reports, func(a, b dashReport) int { return b.CreatedAt.Compare(a.CreatedAt) })
	out.Reports = reports.Reports[:min(len(reports.Reports), dashOverviewReports)]
	return out, nil
}

// dashWorkerGroups are the desktop's worker groups (worker-groups.ts), in order.
var dashWorkerGroups = []string{"Needs you", "Working", "In review", "Ready to merge", "Idle", "Done"}

type dashWorker struct {
	session dashSession
	group   string
	reason  string
	urgency int
}

// dashClassifyWorker mirrors classifyWorker: who owns a worker's next step.
func dashClassifyWorker(s dashSession) dashWorker {
	w := dashWorker{session: s}
	put := func(group, reason string, urgency int) dashWorker {
		w.group, w.reason, w.urgency = group, reason, urgency
		return w
	}
	open := slices.DeleteFunc(slices.Clone(s.PRs), func(pr sessionPRDTO) bool { return pr.State != "open" && pr.State != "draft" })
	has := func(match func(sessionPRDTO) bool) bool { return slices.ContainsFunc(open, match) }
	switch {
	case s.IsTerminated:
		return put("Done", "", 0)
	case s.ProvisionState == "failed":
		return put("Needs you", "Failed to start", 3)
	case s.Activity.State == "blocked":
		return put("Needs you", "Blocked on a prompt", 4)
	case s.Status == "needs_input" || s.Activity.State == "waiting_input":
		return put("Needs you", "Asked you a question", 4)
	case s.Activity.State == "active" || s.Status == "working":
		return put("Working", "", 0)
	case s.Status == "ci_failed" || has(func(pr sessionPRDTO) bool { return pr.CI == "failing" }):
		return put("Needs you", "CI failing", 3)
	case s.Status == "changes_requested" || has(func(pr sessionPRDTO) bool { return pr.Review == "changes_requested" }):
		return put("Needs you", "Changes requested", 3)
	case has(func(pr sessionPRDTO) bool { return pr.Mergeability == "conflicting" }):
		return put("Needs you", "Merge conflicts", 3)
	case s.Status == "mergeable" || s.Status == "approved":
		return put("Ready to merge", "", 0)
	case len(open) > 0:
		return put("In review", "", 0)
	case len(s.PRs) > 0 || s.Status == "merged":
		return put("Done", "", 0)
	}
	return put("Idle", "", 0)
}

// orchestratorWorkers are the project's workers, except those another running
// orchestrator started, grouped and with the most urgent first.
func (m dashModel) orchestratorWorkers(orch dashSession) []dashWorker {
	others := map[string]bool{}
	for _, s := range m.snap.Sessions {
		others[s.ID] = s.Kind == "orchestrator" && s.ID != orch.ID
	}
	var out []dashWorker
	for _, s := range m.snap.Sessions {
		if s.ProjectID == orch.ProjectID && s.Kind != "orchestrator" && !dashIsBot(s) && !others[s.ParentSessionID] {
			out = append(out, dashClassifyWorker(s))
		}
	}
	slices.SortStableFunc(out, func(a, b dashWorker) int {
		return cmp.Or(
			cmp.Compare(slices.Index(dashWorkerGroups, a.group), slices.Index(dashWorkerGroups, b.group)),
			cmp.Compare(b.urgency, a.urgency),
			b.session.UpdatedAt.Compare(a.session.UpdatedAt),
			cmp.Compare(a.session.ID, b.session.ID),
		)
	})
	return out
}

// dashOrchView is the open orchestrator view.
type dashOrchView struct {
	id        string
	info      dashOverview
	loaded    bool
	err       error
	fetching  bool
	stale     bool
	lastFetch time.Time
	// worker is the selected worker's session id.
	worker string
	scroll int
}

type dashOverviewMsg struct {
	info dashOverview
	err  error
}

func (m dashModel) sessionByID(id string) (dashSession, bool) {
	at := slices.IndexFunc(m.snap.Sessions, func(s dashSession) bool { return s.ID == id })
	if at < 0 {
		return dashSession{}, false
	}
	return m.snap.Sessions[at], true
}

func (m dashModel) openOverview(id string) (tea.Model, tea.Cmd) {
	if m.orch.id != id {
		m.orch = dashOrchView{id: id, fetching: m.orch.fetching}
	}
	m.mode = modeOrchestrator
	m.flash = ""
	m.detailOpen = false
	m.orch.scroll = 0
	m.orch.stale = true
	cmd := m.fetchOverview()
	return m, cmd
}

// beginOverview opens the current project's orchestrator view.
func (m dashModel) beginOverview() (tea.Model, tea.Cmd) {
	if sess, ok := m.selected(); ok && sess.Kind == "orchestrator" && m.focus == paneSessions {
		return m.openOverview(sess.ID)
	}
	project := m.spawnProject()
	if project == "" {
		m.setFlash("Select a project in the sidebar first", true)
		return m, nil
	}
	orch, ok := m.projectOrchestrator(project)
	if !ok {
		m.setFlash("No orchestrator is running here. Press O to start one", false)
		return m, nil
	}
	return m.openOverview(orch.ID)
}

func (m *dashModel) fetchOverview() tea.Cmd {
	orch, ok := m.sessionByID(m.orch.id)
	if m.mode != modeOrchestrator || m.orch.fetching || !ok {
		return nil
	}
	m.orch.fetching, m.orch.stale = true, false
	m.orch.lastFetch = m.now()
	backend, ctx := m.backend, m.ctx
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, dashFetchTimeout)
		defer cancel()
		info, err := backend.Overview(ctx, orch)
		info.SessionID = orch.ID
		return dashOverviewMsg{info: info, err: err}
	}
}

func (m dashModel) overviewDue() bool {
	if m.mode != modeOrchestrator || m.orch.fetching {
		return false
	}
	every := dashOverviewIdle
	if m.orch.stale {
		every = dashOverviewGap
		if m.saving() {
			every = dashOverviewGapSaving
			if m.blurred {
				every = dashOverviewGapBackground
			}
		}
	}
	return m.now().Sub(m.orch.lastFetch) >= every
}

func (m dashModel) applyOverview(msg dashOverviewMsg) (tea.Model, tea.Cmd) {
	m.orch.fetching = false
	if msg.info.SessionID != m.orch.id {
		cmd := m.fetchOverview()
		return m, cmd
	}
	m.orch.err = msg.err
	if msg.err == nil {
		m.orch.info, m.orch.loaded = msg.info, true
	}
	return m, nil
}

func (m dashModel) sameOverview(msg dashOverviewMsg) bool {
	return msg.err == nil && m.orch.err == nil && m.orch.loaded && reflect.DeepEqual(msg.info, m.orch.info)
}

// overviewWorker is the selected worker's position, the first when the
// selected one is gone.
func (m dashModel) overviewWorker(workers []dashWorker) int {
	return max(slices.IndexFunc(workers, func(w dashWorker) bool { return w.session.ID == m.orch.worker }), 0)
}

func (m dashModel) handleOverviewKey(keyName string) (tea.Model, tea.Cmd) {
	m.flash = ""
	orch, running := m.sessionByID(m.orch.id)
	workers := m.orchestratorWorkers(orch)
	at := m.overviewWorker(workers)
	step := 0
	switch keyName {
	case "esc", "q", "v":
		m.mode = modeBrowse
		return m, nil
	case "o", "O", "c":
		if running {
			return m.openChat(orch.ID)
		}
	case "ctrl+o":
		if id, ok := m.orchestratorAfter(orch); ok {
			return m.openOverview(id)
		}
		m.setFlash("No other orchestrator is running", false)
	case "r":
		m.orch.stale = true
		cmd, refresh := m.fetchOverview(), m.startRefresh()
		return m, tea.Batch(cmd, refresh)
	case "j", "down":
		step = 1
	case "k", "up":
		step = -1
	case "g", "home":
		m.orch.scroll, step = 0, -len(workers)
	case "G", "end":
		step = len(workers)
		m.orch.scroll = m.overviewMaxScroll()
	case "pgdown", "ctrl+f":
		m.orch.scroll = min(m.orch.scroll+max(m.mainHeight()/2, 1), m.overviewMaxScroll())
	case "pgup", "ctrl+b":
		m.orch.scroll = max(m.orch.scroll-max(m.mainHeight()/2, 1), 0)
	case "enter":
		if len(workers) > 0 {
			m.mode = modeBrowse
			m.focus = paneSessions
			m.selectedID = workers[at].session.ID
			if _, visible := m.selected(); !visible {
				m.projectCursor = 0
				m.filter.SetValue("")
				m.ensureSelection()
			}
			return m.openDetail()
		}
	}
	if step != 0 && len(workers) > 0 {
		m.orch.worker = workers[clampInt(at+step, 0, len(workers)-1)].session.ID
		if keyName != "G" && keyName != "end" && keyName != "g" && keyName != "home" {
			_, line := m.overviewLines(m.mainWidth())
			m.orch.scroll = clampInt(m.orch.scroll, line-m.mainHeight()+2, max(line-1, 0))
			m.orch.scroll = max(m.orch.scroll, 0)
		}
	}
	return m, nil
}

func (m dashModel) overviewMaxScroll() int {
	lines, _ := m.overviewLines(m.mainWidth())
	return max(len(lines)-m.mainHeight(), 0)
}

func (m dashModel) renderOverview(w, h int) []string {
	lines, _ := m.overviewLines(w)
	start := clampInt(m.orch.scroll, 0, max(len(lines)-h, 0))
	lines = slices.Clone(lines[start:min(start+h, len(lines))])
	return lines
}

// overviewLines draws the whole view and returns the selected worker's line.
func (m dashModel) overviewLines(w int) ([]string, int) {
	accent := lipgloss.NewStyle().Foreground(dashColorMerged)
	badge := lipgloss.NewStyle().Bold(true).Reverse(true).Foreground(dashColorMerged)
	attention := lipgloss.NewStyle().Foreground(dashColorNeedsYou)
	inner := max(w-2, 1)
	var lines []string
	add := func(rows ...string) {
		for _, r := range rows {
			lines = append(lines, accent.Render("┃")+" "+r)
		}
	}
	section := func(title string) { add("", accent.Bold(true).Render(fitText(title, inner))) }

	orch, running := m.sessionByID(m.orch.id)
	if !running {
		add(badge.Render(" ◈ ORCHESTRATOR "), "", dashMuted.Render("This orchestrator is no longer running. Press esc to go back."))
		return lines, 0
	}
	info := m.orch.info
	if info.SessionID != orch.ID {
		info = dashOverview{}
	}
	workers := m.orchestratorWorkers(orch)
	at := m.overviewWorker(workers)

	head := badge.Render(" ◈ ORCHESTRATOR ") + " " + dashBold.Render(m.chatTargetLabel(orch.ProjectID))
	if name := dashClean(orch.DisplayName); name != "" {
		head += dashMuted.Render(" · " + name)
	}
	add(fitLine(head, inner))
	tone := dashIndicator(orch)
	now := dashStatusText(orch)
	switch {
	case len(info.Asks) > 0:
		tone, now = toneAttention, "Waiting for your answer"
	case tone == toneWorking && info.Doing != "":
		now = info.Doing
	case tone != toneWorking && !orch.Activity.LastActivityAt.IsZero():
		now += " · last active " + sessionAge(m.now(), orch.Activity.LastActivityAt)
	}
	add(tone.style().Render(fitText(tone.glyph()+" "+now, inner)))
	add(lipgloss.NewStyle().Bold(true).Reverse(true).Render(" o  Chat with this orchestrator ") + dashMuted.Render("  "+dashClean(orch.Harness)))

	if m.orch.err != nil {
		add("", lipgloss.NewStyle().Foreground(dashColorFailure).Render(fitText("Could not read it: "+dashClean(m.orch.err.Error()), inner)))
	}
	if len(info.Asks) == 0 && dashSessionNeedsInput(orch) {
		section("Waiting on you")
		add(attention.Render(fitText("  "+cmp.Or(dashClassifyWorker(orch).reason, now), inner)))
		if orch.Mode == sessionModeTUI {
			add(dashMuted.Render(fitText("  It runs in a terminal. Read and answer it in the desktop app.", inner)))
		}
	}
	if len(info.Asks) > 0 {
		section(fmt.Sprintf("Waiting on you  %d", len(info.Asks)))
		for _, ask := range info.Asks {
			for _, line := range dashWrapBlock(ask, inner, "  ") {
				add(attention.Render(line))
			}
		}
		add(dashMuted.Render(fitText("  Answer in the desktop app, or run: ao session answer "+orch.ID, inner)))
	}

	counts := map[string]int{}
	for _, worker := range workers {
		counts[worker.group]++
	}
	section(fmt.Sprintf("Workers  %d", len(workers)))
	if len(workers) == 0 {
		add(dashMuted.Render("  No workers yet. Ask it for something and it starts them."))
	}
	selLine, group := 0, ""
	for i, worker := range workers {
		if worker.group != group {
			group = worker.group
			style := dashMuted
			if group == "Needs you" {
				style = attention
			}
			add(style.Render(fmt.Sprintf("  %s %d", group, counts[group])))
		}
		if i == at {
			selLine = len(lines)
		}
		add(m.renderOverviewWorker(worker, i == at, inner))
	}

	if len(info.Reports) > 0 {
		section("Latest reports")
		for _, r := range info.Reports {
			who := r.SessionID
			if s, ok := m.sessionByID(r.SessionID); ok {
				who = dashSessionTitle(s)
			}
			text := dashClean(cmp.Or(r.Note, r.Message))
			whoW := clampInt(inner/4, 8, 24)
			add("  " + dashMuted.Render(fitText(strings.TrimSuffix(sessionAge(m.now(), r.CreatedAt), " ago"), 5)) + fitText(who, whoW) + " " +
				dashReportStyle(r.State).Render(fitText(dashSentence(r.State), 12)) + " " + fitText(text, max(inner-whoW-21, 1)))
		}
	}
	if info.Reply != "" {
		section("Its last message")
		reply := dashWrapBlock(info.Reply, inner, "  ")
		if len(reply) > dashOverviewReply {
			reply = append(reply[:dashOverviewReply], dashMuted.Render("  … press o to read it all"))
		}
		add(reply...)
	}
	if !m.orch.loaded && m.orch.err == nil {
		add("", dashMuted.Render("Loading reports and chat…"))
	}
	for _, problem := range info.Problems {
		add("", dashMuted.Render(fitText("Could not read "+dashClean(problem), inner)))
	}
	return lines, selLine
}

func dashReportStyle(state string) lipgloss.Style {
	switch state {
	case "blocked", "needs_input", "stuck":
		return lipgloss.NewStyle().Foreground(dashColorNeedsYou)
	case "done":
		return lipgloss.NewStyle().Foreground(dashColorReady)
	}
	return dashMuted
}

func (m dashModel) renderOverviewWorker(worker dashWorker, selected bool, w int) string {
	s := worker.session
	tone := dashIndicator(s)
	if worker.group == "Needs you" {
		tone = toneAttention
	}
	base, cursor := dashPlain, " "
	if selected {
		base, cursor = dashBold.Background(dashColorSelected), "›"
	}
	pr, _, _ := dashPRCells(s)
	if pr == "-" {
		pr = ""
	}
	age := strings.TrimSuffix(dashAge(m, s), " ago")
	status := cmp.Or(worker.reason, dashStatusText(s))
	statusW := clampInt(w/3, 8, 24)
	titleW := max(w-statusW-20, 6)
	return base.Render("  "+cursor+" ") + tone.style().Inherit(base).Render(tone.glyph()) +
		base.Render(" "+fitText(dashSessionTitle(s), titleW)+" ") + tone.style().Inherit(base).Render(fitText(status, statusW)) +
		base.Render(" "+fitText(pr, 7)+fitText(age, 5))
}
