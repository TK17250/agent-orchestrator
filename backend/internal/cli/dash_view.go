package cli

import (
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// Semantic colours from DESIGN.md "Operational state and color", repainted by
// dashApplyTheme. Every
// coloured glyph is paired with a distinct shape and a text label, so colour
// never carries meaning alone.
var (
	dashColorWorking  = lipgloss.Color("#60a5fa")
	dashColorNeedsYou = lipgloss.Color("#f06445")
	dashColorValidate = lipgloss.Color("#e58bb5")
	dashColorReview   = lipgloss.Color("#f59e0b")
	dashColorReady    = lipgloss.Color("#4ade80")
	dashColorMerged   = lipgloss.Color("#c084fc")
	dashColorFailure  = lipgloss.Color("#ef4444")
	dashColorMuted    = lipgloss.Color("#8a8a8a")
	dashColorSelected = lipgloss.Color("#2b3140")
	dashColorAccent   = lipgloss.Color("#338ad3")

	dashMuted = lipgloss.NewStyle().Foreground(dashColorMuted)
	dashRule  = lipgloss.NewStyle().Foreground(lipgloss.Color("#4a4a4a"))
	// dashEdge draws the board's dividers and card boxes, stronger than a rule.
	dashEdge  = lipgloss.NewStyle().Foreground(lipgloss.Color("#7a7a7a"))
	dashBold  = lipgloss.NewStyle().Bold(true)
	dashPlain = lipgloss.NewStyle()
)

// dashTone is the one status signal a row carries, mirroring the desktop
// sidebar's row indicator: the working spinner first, then what the user has
// to act on, then the PR state, else a quiet dot.
type dashTone int

const (
	toneQuiet dashTone = iota
	toneWorking
	toneAttention
	toneReview
	toneReady
	toneMerged
)

func (t dashTone) glyph() string {
	switch t {
	case toneWorking:
		return "◐"
	case toneAttention:
		return "▲"
	case toneReview:
		return "◆"
	case toneReady, toneMerged:
		return "✓"
	default:
		return " "
	}
}

func (t dashTone) style() lipgloss.Style {
	switch t {
	case toneWorking:
		return lipgloss.NewStyle().Foreground(dashColorWorking)
	case toneAttention:
		return lipgloss.NewStyle().Foreground(dashColorNeedsYou)
	case toneReview:
		return lipgloss.NewStyle().Foreground(dashColorReview)
	case toneReady:
		return lipgloss.NewStyle().Foreground(dashColorReady)
	case toneMerged:
		return lipgloss.NewStyle().Foreground(dashColorMerged)
	default:
		return dashMuted
	}
}

// dashSessionNeedsInput mirrors the desktop's sessionNeedsInput.
func dashSessionNeedsInput(s dashSession) bool {
	return s.Status == "needs_input" || s.Activity.State == "waiting_input" || s.Activity.State == "blocked" ||
		s.DisplayStatus == "Blocked" || s.DisplayStatus == "Needs input"
}

// dashIndicator mirrors the desktop's getSessionRowIndicator from the
// daemon-derived displayStatus and kanbanColumn; it derives nothing new.
func dashIndicator(s dashSession) dashTone {
	display := s.DisplayStatus
	if display == "Terminated" || s.Status == "terminated" || display == "Closed without merge" {
		return toneQuiet
	}
	if s.ProvisionState == "provisioning" || s.Activity.State == "active" {
		return toneWorking
	}
	if dashSessionNeedsInput(s) {
		return toneAttention
	}
	switch display {
	case "CI failing", "Merge conflicts", "Changes requested":
		return toneAttention
	case "":
		if s.Status == "ci_failed" || s.Status == "changes_requested" {
			return toneAttention
		}
	}
	switch s.KanbanColumn {
	case "needs_review":
		if display == "Draft" {
			return toneQuiet
		}
		return toneReview
	case "validating":
		if display == "Review failed" {
			return toneReview
		}
	case "ready":
		switch display {
		case "Merged":
			return toneMerged
		case "Mergeable", "Approved":
			return toneReady
		}
	}
	return toneQuiet
}

// dashLaneLabel is the desktop board's lane name for a Kanban column.
func dashLaneLabel(column string) string {
	switch column {
	case "building":
		return "Building"
	case "validating":
		return "Validating"
	case "needs_review":
		return "In review"
	case "ready":
		return "Ready"
	case "archive":
		return "Archive"
	default:
		return ""
	}
}

func dashLaneColor(column string) lipgloss.Style {
	switch column {
	case "building":
		return lipgloss.NewStyle().Foreground(dashColorWorking)
	case "validating":
		return lipgloss.NewStyle().Foreground(dashColorValidate)
	case "needs_review":
		return lipgloss.NewStyle().Foreground(dashColorReview)
	case "ready":
		return lipgloss.NewStyle().Foreground(dashColorReady)
	default:
		return dashMuted
	}
}

func dashStatusText(s dashSession) string {
	if s.DisplayStatus != "" {
		return dashClean(s.DisplayStatus)
	}
	return dashSentence(s.Status)
}

func dashCILabel(state string) string {
	switch state {
	case "passing", "failing", "pending":
		return dashSentence(state)
	}
	return ""
}

func dashReviewLabel(decision string) string {
	switch decision {
	case "approved", "changes_requested", "review_required":
		return dashSentence(decision)
	}
	return ""
}

func dashActivityLabel(state string) string {
	switch state {
	case "active":
		return "Working"
	case "waiting_input":
		return "Waiting for input"
	case "":
		return "-"
	default:
		return dashSentence(state)
	}
}

// dashSentence turns an enum value such as "needs_input" into "Needs input".
func dashSentence(v string) string {
	v = strings.TrimSpace(strings.ReplaceAll(dashClean(v), "_", " "))
	if v == "" {
		return "-"
	}
	r := []rune(v)
	r[0] = unicode.ToUpper(r[0])
	return string(r)
}

// dashClean makes daemon-provided text safe for one terminal line: escape
// sequences and control or bidi-format characters are removed (session
// names, reports and turns are untrusted model output) and whitespace runs
// collapse to one space.
func dashClean(s string) string {
	s = ansi.Strip(s)
	var b strings.Builder
	pendingSpace := false
	for _, r := range s {
		switch {
		case unicode.IsSpace(r) || unicode.IsControl(r):
			pendingSpace = b.Len() > 0
			continue
		case unicode.Is(unicode.Cf, r):
			continue
		}
		if pendingSpace {
			b.WriteByte(' ')
			pendingSpace = false
		}
		b.WriteRune(r)
	}
	return b.String()
}

func dashProjectName(p projectSummary) string {
	if name := dashClean(p.Name); name != "" {
		return name
	}
	return p.ID
}

func dashSessionTitle(s dashSession) string {
	if name := dashClean(s.DisplayName); name != "" {
		return name
	}
	return s.ID
}

// fitText truncates s to w cells and pads it to exactly w.
func fitText(s string, w int) string {
	if w <= 0 {
		return ""
	}
	s = ansi.Truncate(s, w, "…")
	if pad := w - ansi.StringWidth(s); pad > 0 {
		s += strings.Repeat(" ", pad)
	}
	return s
}

// fitLine pads or truncates an already styled line to w cells.
func fitLine(s string, w int) string {
	if w <= 0 {
		return ""
	}
	if ansi.StringWidth(s) > w {
		s = ansi.Truncate(s, w, "…")
	}
	if pad := w - ansi.StringWidth(s); pad > 0 {
		s += strings.Repeat(" ", pad)
	}
	return s
}

func (m dashModel) sidebarWidth() int {
	if m.width < 60 || m.mode == modeHelp {
		return 0
	}
	return min(28, max(18, m.width/5))
}

func (m dashModel) mainWidth() int {
	if sw := m.sidebarWidth(); sw > 0 {
		return max(m.width-sw-3, 10)
	}
	return max(m.width, 10)
}

func (m dashModel) bodyHeight() int {
	return max(m.height-4, 3)
}

// dashFrameMaxAge bounds a reused frame, so ages such as "2m ago" stay right.
const dashFrameMaxAge = 15 * time.Second

// dashFrame is the last drawn screen. Working agents publish many changes a
// second, and drawing costs far more than handling them.
type dashFrame struct {
	valid bool
	at    time.Time
	view  tea.View
}

// View renders the full screen in the alternate buffer.
func (m dashModel) View() tea.View {
	if m.frame.valid && m.now().Sub(m.frame.at) < dashFrameMaxAge {
		return m.frame.view
	}
	v := tea.NewView(m.render())
	v.AltScreen = true
	v.ReportFocus = true
	if m.mode == modeChat && m.prefs.ChatMouse || m.mode == modeOrchestrator {
		v.MouseMode = tea.MouseModeCellMotion
	}
	if m.canvasReady {
		v.BackgroundColor, v.ForegroundColor = m.canvasBG, m.canvasFG
	}
	*m.frame = dashFrame{valid: true, at: m.now(), view: v}
	return v
}

func (m dashModel) render() string {
	width := max(m.width, 20)
	sw := m.sidebarWidth()
	rule := func(joint string) string {
		if sw == 0 {
			return dashRule.Render(strings.Repeat("─", width))
		}
		return dashRule.Render(strings.Repeat("─", sw+1) + joint + strings.Repeat("─", max(width-sw-2, 0)))
	}
	lines := []string{fitLine(m.renderHeader(width), width), rule("┬")}

	bodyH := m.bodyHeight()
	mainLines := m.renderMain(m.mainWidth(), bodyH)
	var sideLines []string
	if sw > 0 {
		sideLines = m.renderSidebar(sw, bodyH)
	}
	divider := dashRule.Render(" │ ")
	for i := range bodyH {
		main := ""
		if i < len(mainLines) {
			main = mainLines[i]
		}
		if sw == 0 {
			lines = append(lines, fitLine(main, width))
			continue
		}
		side := ""
		if i < len(sideLines) {
			side = sideLines[i]
		}
		lines = append(lines, fitLine(side, sw)+divider+fitLine(main, m.mainWidth()))
	}
	lines = append(lines, rule("┴"), fitLine(m.renderFooter(width), width))
	return strings.Join(lines, "\n")
}

func (m dashModel) renderHeader(width int) string {
	scope := "All projects"
	projects := m.projects()
	if m.scope != "" && len(projects) == 1 {
		scope = dashProjectName(projects[0])
	} else if m.projectCursor > 0 && m.projectCursor <= len(projects) {
		scope = dashProjectName(projects[m.projectCursor-1])
	}
	left := dashBold.Render(scope)

	var right []string
	if m.loaded {
		working, needYou := 0, 0
		for _, s := range m.snap.Sessions {
			switch dashIndicator(s) {
			case toneWorking:
				working++
			case toneAttention:
				needYou++
			}
		}
		right = append(right,
			dashMuted.Render(fmt.Sprintf("%d session%s", len(m.snap.Sessions), pluralS(len(m.snap.Sessions)))),
			dashMuted.Render(fmt.Sprintf("%d working", working)))
		if m.snap.Unread > 0 {
			right = append(right, dashMuted.Render(fmt.Sprintf("%d new notification%s", m.snap.Unread, pluralS(m.snap.Unread))))
		}
		if needYou > 0 {
			verb := "need"
			if needYou == 1 {
				verb = "needs"
			}
			right = append(right, toneAttention.style().Render(fmt.Sprintf("%d %s you", needYou, verb)))
		}
	}
	switch {
	case m.daemonDown:
		right = append(right, lipgloss.NewStyle().Foreground(dashColorFailure).Render("● Daemon not reachable"))
	case m.live:
		right = append(right, toneReady.style().Render("● Live"))
	default:
		right = append(right, dashMuted.Render("○ Polling"))
	}
	status := strings.Join(right, "   ")
	for len(right) > 1 && ansi.StringWidth(left)+2+ansi.StringWidth(status) > width {
		right = right[1:]
		status = strings.Join(right, "   ")
	}
	gap := width - ansi.StringWidth(left) - ansi.StringWidth(status)
	if gap < 2 {
		return left
	}
	return left + strings.Repeat(" ", gap) + status
}

func (m dashModel) renderSidebar(w, h int) []string {
	if m.mode == modeSettings {
		return m.renderSettingsNav(w, h)
	}
	projects := m.projects()
	lines := []string{dashMuted.Render("Projects")}
	rows := m.sidebarRows()
	at := m.sidebarIndex(rows)
	for i, row := range rows {
		cursor, base := " ", dashPlain
		if i == at {
			cursor, base = "›", dashBold
			if m.focus == paneProjects {
				base = base.Background(dashColorSelected)
			}
		}
		if row.session.ID != "" {
			tone := dashIndicator(row.session)
			glyph := tone.style().Inherit(base)
			lines = append(lines, base.Render(cursor+"   ")+glyph.Render(tone.glyph())+base.Render(" "+fitText(dashSessionTitle(row.session), w-6)))
			continue
		}
		label, count := "All projects", len(m.snap.Sessions)
		if row.project > 0 {
			p := projects[row.project-1]
			marker := "▸"
			if m.expanded(p.ID) {
				marker = "▾"
			}
			label, count = marker+" "+dashProjectName(p), 0
			for _, s := range m.snap.Sessions {
				if s.ProjectID == p.ID {
					count++
				}
			}
		}
		n := fmt.Sprint(count)
		lines = append(lines, base.Render(cursor+" "+fitText(label, w-3-len(n))+" ")+base.Bold(false).Foreground(dashColorMuted).Render(n))
	}
	return clipLines(lines, h, at+1)
}

// clipLines returns at most h lines, scrolled so that line keep is visible.
func clipLines(lines []string, h, keep int) []string {
	if len(lines) <= h {
		return lines
	}
	start := 0
	if keep >= h {
		start = keep - h + 1
	}
	end := min(start+h, len(lines))
	return lines[start:end]
}

// renderNotice is the daemon trouble shown above most views.
func (m dashModel) renderNotice() []string {
	var lines []string
	if m.daemonDown {
		lines = append(lines,
			lipgloss.NewStyle().Foreground(dashColorFailure).Render("The Orchestrator daemon is not reachable."),
			dashMuted.Render("Start it with `ao start`. This dashboard then reconnects."),
			"")
	} else if m.fetchErr != nil {
		lines = append(lines, lipgloss.NewStyle().Foreground(dashColorFailure).Render("Refresh failed: "+dashClean(m.fetchErr.Error())), "")
	}
	return lines
}

// mainHeight is the height of a view under the notice.
func (m dashModel) mainHeight() int {
	return m.bodyHeight() - len(m.renderNotice())
}

func (m dashModel) renderMain(w, h int) []string {
	lines := m.renderNotice()
	switch {
	case m.mode == modeSettings:
		return m.renderSettings(w, h)
	case m.mode == modeGit:
		return append(lines, m.renderGit(w, h-len(lines))...)
	case m.mode == modeHelp:
		return append(lines, m.renderHelp(w)...)
	case m.mode == modeQuit:
		return append(lines, m.renderQuit(w)...)
	case m.mode == modeSend:
		return append(lines, m.renderSend(w)...)
	case m.mode == modeKill:
		return append(lines, m.renderKill(w)...)
	case m.mode == modeSpawn:
		return append(lines, m.renderSpawn(w)...)
	case m.mode == modeAddProject:
		return append(lines, m.renderAddProject(w)...)
	case m.mode == modeNewChat:
		return append(lines, m.renderNewChat(w)...)
	case m.mode == modeChat:
		return append(lines, m.renderChat(w)...)
	case m.mode == modeOrchestrator:
		return append(lines, m.renderOverview(w, h-len(lines))...)
	case m.mode == modeDiff:
		return append(lines, m.renderDiff(w, h-len(lines))...)
	case m.mode == modeArchive:
		return append(lines, m.renderArchive(w, h-len(lines))...)
	case m.mode == modeInbox:
		return append(lines, m.renderInbox(w, h-len(lines))...)
	case !m.loaded:
		if m.daemonDown {
			return lines
		}
		return append(lines, dashMuted.Render("Loading…"))
	case m.detailOpen:
		return clipLines(append(lines, m.renderDetail(w)...), h, 0)
	}
	if m.boardOn() && (len(m.snap.Projects) > 0 || len(m.snap.Sessions) > 0) {
		return append(lines, m.renderBoard(w, h-len(lines))...)
	}
	return append(lines, m.renderTable(w, h-len(lines))...)
}

const dashColumnGap = 2

type dashColumn struct {
	title string
	width int
}

// dashTableColumns picks the columns that fit, dropping the least important
// first.
func dashTableColumns(w int) []dashColumn {
	cols := []dashColumn{
		{title: "Session", width: 18},
		{title: "Agent", width: 11},
		{title: "Status", width: 19},
		{title: "Branch", width: 11},
		{title: "PR", width: 6},
		{title: "CI", width: 7},
		{title: "Review", width: 17},
		{title: "Updated", width: 7},
	}
	dropOrder := []string{"Branch", "Agent", "Review", "Updated", "CI"}
	used := func() int {
		total := 1 // cursor and glyph, less the first column's smaller gap
		for _, c := range cols {
			total += c.width + dashColumnGap
		}
		return total
	}
	for _, name := range dropOrder {
		if used() <= w {
			break
		}
		for i, c := range cols {
			if c.title == name {
				cols = append(cols[:i], cols[i+1:]...)
				break
			}
		}
	}
	// Spare width goes to the name first, then the branch, then the name again.
	spare := w - used()
	grow := map[string]int{"Session": 14, "Branch": 20}
	for i := range cols {
		if add := min(spare, grow[cols[i].title]); add > 0 {
			cols[i].width += add
			spare -= add
		}
	}
	if spare > 0 {
		cols[0].width += spare
	}
	return cols
}

// renderTable lists sessions grouped by project, scrolled to the selected row.
// Only the rows on screen are drawn.
func (m dashModel) renderTable(w, h int) []string {
	var lines []string
	if q := strings.TrimSpace(m.filter.Value()); q != "" && m.mode != modeFilter {
		lines = append(lines, dashFilterNote(q, w), "")
	}
	projects := m.projects()
	if len(projects) == 0 && len(m.snap.Sessions) == 0 {
		return append(lines,
			"No projects yet.",
			dashMuted.Render("Press a to create, open or clone one."))
	}
	visible := m.visibleSessions()
	if len(visible) == 0 {
		if q := strings.TrimSpace(m.filter.Value()); q != "" {
			return append(lines, fmt.Sprintf("No sessions match “%s”.", dashClean(q)))
		}
		return append(lines, "No active sessions.", dashMuted.Render("Press c to start a chat or n to start a worker."))
	}

	cols := dashTableColumns(w)
	// Rows are cursor + glyph, then a gap + cell per column; align with them.
	header := "  "
	for i, c := range cols {
		header += strings.Repeat(" ", dashCellGap(i)) + fitText(c.title, c.width)
	}
	lines = append(lines, dashMuted.Render(header))

	names := map[string]string{}
	for _, p := range projects {
		names[p.ID] = dashProjectName(p)
	}
	grouped := m.projectCursor == 0 && (m.scope == "" || len(projects) != 1)
	counts := map[string]int{}
	for _, s := range visible {
		counts[s.ProjectID]++
	}
	selLine := 0
	rows := make(map[int]dashSession, len(visible))
	current := "\x00"
	for _, s := range visible {
		if grouped && s.ProjectID != current {
			current = s.ProjectID
			name := names[s.ProjectID]
			if name == "" {
				name = s.ProjectID
			}
			if name == "" {
				name = "No project"
			}
			lines = append(lines, "", dashBold.Render(name)+dashMuted.Render(fmt.Sprintf("  %d", counts[s.ProjectID])))
		}
		if s.ID == m.selectedID {
			selLine = len(lines)
		}
		rows[len(lines)] = s
		lines = append(lines, "")
	}
	start := 0
	if len(lines) > h {
		start = max(selLine-h+1, 0)
	}
	end := min(start+max(h, 1), len(lines))
	for at := start; at < end; at++ {
		if s, ok := rows[at]; ok {
			lines[at] = m.renderRow(s, cols, s.ID == m.selectedID)
		}
	}
	return lines[start:end]
}

func (m dashModel) renderRow(s dashSession, cols []dashColumn, selected bool) string {
	highlight := selected && m.focus == paneSessions && m.mode == modeBrowse
	paint := func(text string, st lipgloss.Style) string {
		if highlight {
			st = st.Background(dashColorSelected)
		}
		return st.Render(text)
	}
	tone := dashIndicator(s)
	cursor := " "
	if selected {
		cursor = "›"
	}
	var b strings.Builder
	b.WriteString(paint(cursor, dashPlain))
	b.WriteString(paint(tone.glyph(), tone.style()))
	pr, ci, review := dashPRCells(s)
	for i, c := range cols {
		var text string
		st := dashPlain
		switch c.title {
		case "Session":
			text = dashRowTitle(s)
			if selected {
				st = st.Bold(true)
			}
		case "Agent":
			text = dashClean(s.Harness)
			st = dashMuted
		case "Status":
			text, st = dashStatusText(s), tone.style()
		case "Branch":
			text = dashClean(s.Branch)
			st = dashMuted
		case "PR":
			text = pr
			st = dashMuted
		case "CI":
			text, st = ci, dashMuted
		case "Review":
			text, st = review, dashMuted
		case "Updated":
			text = strings.TrimSuffix(dashAge(m, s), " ago")
			st = dashMuted
		}
		b.WriteString(paint(strings.Repeat(" ", dashCellGap(i)), dashPlain))
		b.WriteString(paint(fitText(text, c.width), st))
	}
	return b.String()
}

// dashCellGap is the space before column i; the first follows the glyph.
func dashCellGap(i int) int {
	if i == 0 {
		return 1
	}
	return dashColumnGap
}

// dashRowTitle names a list row; the orchestrator is its project's.
func dashRowTitle(s dashSession) string {
	if s.Kind != "orchestrator" {
		return dashSessionTitle(s)
	}
	return strings.TrimSpace("Orchestrator  " + dashClean(s.DisplayName))
}

func dashFilterNote(query string, w int) string {
	note := fitText("Filter: "+dashClean(query), min(w, 8+ansi.StringWidth(dashClean(query))))
	return note + "   " + dashKeys(w-ansi.StringWidth(note)-3, [2]string{"esc", "clear"})
}

// dashPRCells summarizes a session's PRs: the first PR's number (with a count
// of any others), and that PR's CI and review state.
func dashPRCells(s dashSession) (num, ci, review string) {
	if len(s.PRList) == 0 {
		return "", "", ""
	}
	pr := s.PRList[0]
	num = fmt.Sprintf("#%d", pr.Number)
	if len(s.PRList) > 1 {
		num += fmt.Sprintf("+%d", len(s.PRList)-1)
	}
	return num, dashCILabel(pr.CI), dashReviewLabel(pr.Review)
}

func dashAge(m dashModel, s dashSession) string {
	at := s.LastEventAt
	if at.IsZero() {
		at = s.Activity.LastActivityAt
	}
	if at.IsZero() {
		at = s.UpdatedAt
	}
	return sessionAge(m.now(), at)
}

func (m dashModel) renderDetail(w int) []string {
	s, ok := m.selected()
	if !ok {
		return []string{dashMuted.Render("No session selected.")}
	}
	tone := dashIndicator(s)
	status := tone.style().Render(strings.TrimSpace(tone.glyph() + " " + dashStatusText(s)))
	if lane := dashLaneLabel(s.KanbanColumn); lane != "" && lane != dashStatusText(s) {
		status += "   " + dashMuted.Render(lane)
	}
	lines := []string{dashBold.Render(fitText(dashSessionTitle(s), w)), status, ""}
	lines = append(lines, dashDetailPRs(s, w)...)

	field := func(label, value string) {
		if strings.TrimSpace(value) == "" {
			return
		}
		lines = append(lines, dashMuted.Render(fitText(label, 10))+" "+fitText(value, max(w-11, 1)))
	}
	project := s.ProjectID
	for _, p := range m.snap.Projects {
		if p.ID == s.ProjectID {
			project = dashProjectName(p)
		}
	}
	agent := dashClean(s.Harness)
	if model := dashClean(s.Model); model != "" {
		agent += "  " + model
	}
	activity := dashActivityLabel(s.Activity.State)
	if !s.Activity.LastActivityAt.IsZero() {
		activity += "  " + sessionAge(m.now(), s.Activity.LastActivityAt)
	}
	field("Session", s.ID)
	field("Project", project)
	if s.Kind == "orchestrator" {
		field("Kind", "Orchestrator")
	}
	field("Agent", agent)
	field("Branch", dashClean(formatBranchState(s.sessionDTO)))
	field("Issue", dashClean(s.IssueID))
	field("Activity", activity)
	if !s.CreatedAt.IsZero() {
		field("Created", sessionAge(m.now(), s.CreatedAt))
	}

	if m.detail.SessionID != s.ID {
		if m.detailLoading {
			lines = append(lines, "", dashMuted.Render("Loading reports and turns…"))
		}
		return lines
	}
	if len(m.detail.Reports) > 0 {
		lines = append(lines, "", dashBold.Render("Reports"))
		for _, r := range m.detail.Reports {
			text := dashClean(r.Note)
			if text == "" {
				text = dashClean(r.Message)
			}
			if r.RepeatCount > 1 {
				text += fmt.Sprintf(" (×%d)", r.RepeatCount)
			}
			lines = append(lines, "  "+dashMuted.Render(fitText(sessionAge(m.now(), r.CreatedAt), 8))+" "+
				fitText(dashSentence(r.State), 12)+" "+fitText(text, max(w-24, 1)))
		}
	}
	if len(m.detail.Turns) > 0 {
		lines = append(lines, "", dashBold.Render("Recent turns"))
		for _, t := range m.detail.Turns {
			age := ""
			if !t.At.IsZero() {
				age = sessionAge(m.now(), t.At)
			}
			lines = append(lines, "  "+dashMuted.Render(fitText(age, 8))+" "+fitText(dashClean(t.UserRequest), max(w-11, 1)))
			if reply := dashClean(t.AgentResponse); reply != "" {
				lines = append(lines, strings.Repeat(" ", 11)+dashMuted.Render(fitText(reply, max(w-11, 1))))
			}
		}
	}
	if len(m.detail.Reports) == 0 && len(m.detail.Turns) == 0 && len(m.detail.Problems) == 0 {
		lines = append(lines, "", dashMuted.Render("No reports or turns yet."))
	}
	for _, p := range m.detail.Problems {
		lines = append(lines, dashMuted.Render(fitText("Could not read "+dashClean(p), w)))
	}
	return lines
}

func (m dashModel) renderSend(w int) []string {
	title := "Message"
	if s, ok := m.selected(); ok {
		title = "Message to " + dashSessionTitle(s)
	}
	return append([]string{dashBold.Render(fitText(title, w)), ""}, strings.Split(m.compose.View(), "\n")...)
}

func (m dashModel) renderKill(w int) []string {
	name := m.killTarget
	for _, s := range m.snap.Sessions {
		if s.ID == m.killTarget {
			name = dashSessionTitle(s) + " (" + s.ID + ")"
		}
	}
	return []string{
		lipgloss.NewStyle().Foreground(dashColorFailure).Bold(true).Render(fitText("Kill "+name+"?", w)),
		"",
		"The agent stops and the session moves to the archive.",
		dashMuted.Render("Uncommitted changes are kept."),
	}
}

func (m dashModel) renderSpawn(w int) []string {
	project := m.spawnTarget
	for _, p := range m.snap.Projects {
		if p.ID == m.spawnTarget {
			project = dashProjectName(p)
		}
	}
	return slices.Concat([]string{
		dashBold.Render(fitText("New worker in "+project, w)),
		"",
		dashFieldLabel("Task name", m.spawnField == spawnFieldName),
		"  " + m.spawnName.View(),
		"",
		dashFieldLabel("Prompt", m.spawnField == spawnFieldPrompt),
	}, strings.Split(m.spawnPrompt.View(), "\n"), []string{""},
		m.renderSpawnPicker(spawnFieldAgent, w), m.renderSpawnPicker(spawnFieldModel, w), m.renderSpawnPicker(spawnFieldEffort, w))
}

// renderQuit asks before stopping a daemon that has sessions mid-turn.
func (m dashModel) renderQuit(w int) []string {
	f := m.quitPlan.InFlight
	lines := []string{
		dashBold.Render(fitText("Stop the Orchestrator daemon?", w)),
		"",
		fmt.Sprintf("This dashboard started it, and %d session%s %s mid-turn.", f.Total(), pluralS(f.Total()), isAre(f.Total())),
	}
	if f.Interrupted > 0 {
		lines = append(lines, lipgloss.NewStyle().Foreground(dashColorNeedsYou).Render(
			fmt.Sprintf("  %d Chat session%s would be interrupted: the agent stops with the daemon.", f.Interrupted, pluralS(f.Interrupted))))
	}
	if n := f.Unsupervised; n > 0 {
		verb, pronoun := "keep", "them"
		if n == 1 {
			verb, pronoun = "keeps", "it"
		}
		lines = append(lines, fmt.Sprintf("  %d %s running, but AO stops tracking %s until the daemon starts again.", n, verb, pronoun))
	}
	return append(lines, "",
		"enter  Stop the daemon",
		"k      Keep it running",
		"esc    Stay in the dashboard")
}

func (m dashModel) renderHelp(w int) []string {
	groups := [][][2]string{{
		{"j k ↓ ↑", "Move"},
		{"g G", "First, last"},
		{"tab h l", "Switch pane"},
		{"enter", "Open"},
		{"esc", "Close or clear"},
		{"/", "Filter sessions"},
		{"r", "Refresh"},
	}, {
		{"b", "List or board"},
		{"v", "Orchestrator"},
		{"i", "Notifications"},
		{"A", "Archive"},
		{"space", "Project's workers"},
		{"s", "Settings"},
		{"t", "Color theme"},
		{"q", "Quit"},
	}, {
		{"o", "Session chat"},
		{"O", "Orchestrator chat"},
		{"m", "Send a message"},
		{"p", "Commit, push, PR"},
		{"d", "Changed files"},
		{"x", "Kill the session"},
	}, {
		{"n", "New worker"},
		{"c", "New chat"},
		{"a", "Add project"},
	}}
	column := func(groups [][][2]string, w int, gap bool) []string {
		var out []string
		for i, g := range groups {
			if i > 0 && gap {
				out = append(out, "")
			}
			for _, r := range g {
				out = append(out, fitText(r[0], 9)+dashMuted.Render(fitText(r[1], max(w-9, 1))))
			}
		}
		return out
	}
	lines := []string{dashBold.Render("Keyboard shortcuts"), ""}
	if w < 54 {
		lines = append(lines, column(groups, w, false)...)
	} else {
		colW := min(w/2, 44)
		left, right := column(groups[:2], colW, true), column(groups[2:], colW, true)
		for i := range left {
			row := ""
			if i < len(right) {
				row = right[i]
			}
			lines = append(lines, fitLine(left[i], colW)+row)
		}
	}
	marks := ""
	for _, t := range []struct {
		tone  dashTone
		label string
	}{{toneAttention, "needs you"}, {toneWorking, "working"}, {toneReview, "in review"}, {toneReady, "ready"}, {toneMerged, "merged"}} {
		marks += t.tone.style().Render(t.tone.glyph()) + " " + dashMuted.Render(t.label) + "   "
	}
	lines = append(lines, "", fitLine(marks, w))
	if role := dashClean(m.snap.DaemonRole); role != "" {
		lines = append(lines, "", dashMuted.Render(fitText(role, w)))
	}
	return lines
}

func (m dashModel) renderFooter(width int) string {
	if m.mode == modeFilter {
		return m.filter.View()
	}
	if m.busy != "" {
		return lipgloss.NewStyle().Foreground(dashColorWorking).Render(m.busy)
	}
	if m.flash != "" {
		color := dashColorReady
		if m.flashErr {
			color = dashColorFailure
		}
		return lipgloss.NewStyle().Foreground(color).Render(fitText(m.flash, width))
	}
	return dashKeys(width, m.footerKeys()...)
}

// footerKeys are the current view's main keys, the most useful first.
func (m dashModel) footerKeys() [][2]string {
	back, cancel, newline, next, help := [2]string{"esc", "back"}, [2]string{"esc", "cancel"}, [2]string{"ctrl+j", "newline"}, [2]string{"tab", "next field"}, [2]string{"?", "help"}
	yes := func(label string) [][2]string {
		return [][2]string{{"y", label}, {"any other key", "cancel"}}
	}
	switch m.mode {
	case modeSend:
		return [][2]string{{"enter", "send"}, cancel, newline}
	case modeKill:
		return yes("kill")
	case modeSpawn:
		switch {
		case m.spawnField == spawnFieldName:
			return [][2]string{{"enter", "next"}, cancel}
		case m.spawnField > spawnFieldPrompt:
			return [][2]string{{"←/→", "choose"}, {"enter", "start"}, cancel, next}
		}
		return [][2]string{{"enter", "start"}, cancel, newline, next}
	case modeHelp:
		return [][2]string{{"any key", "close"}}
	case modeQuit:
		return nil
	case modeAddProject:
		switch {
		case m.addConfirmInit:
			return yes("initialize Git and add it")
		case m.addField == addFieldSource:
			return [][2]string{{"←/→", "choose"}, next, cancel}
		case m.addField == addFieldURL:
			return [][2]string{{"enter", "next"}, cancel}
		}
		return [][2]string{{"enter", "add"}, cancel, next}
	case modeNewChat:
		if m.newChatField == chatFieldTarget {
			return [][2]string{{"←/→", "choose"}, next, cancel}
		}
		return [][2]string{{"enter", "start"}, cancel, next, newline}
	case modeChat:
		if ask, ok := m.currentAsk(); ok && m.answer.focused {
			keys := [][2]string{{"enter", "choose"}, {"↓/↑", "move"}, {"esc", "back to your message"}, {"ctrl+x", "stop"}}
			if _, field, _, _ := m.askQuestion(ask); field.Type == "array" {
				keys = slices.Insert(keys, 1, [2]string{"space", "tick"})
			}
			return keys
		}
		if _, ok := m.currentAsk(); ok {
			return [][2]string{{"tab", "answer"}, {"enter", "send"}, back, {"ctrl+x", "stop"}, {"pgup/pgdn", "scroll"}}
		}
		if m.chatWorking() {
			return [][2]string{{"enter", "send"}, back, {"ctrl+x", "stop"}, newline, {"pgup/pgdn", "scroll"}, {"ctrl+g", "git"}, {"ctrl+o", "orchestrator"}}
		}
		return [][2]string{{"enter", "send"}, back, newline, {"pgup/pgdn", "scroll"}, {"ctrl+g", "git"}, {"ctrl+o", "orchestrator"}}
	case modeOrchestrator:
		return [][2]string{{"o", "chat"}, {"enter", "open worker"}, back, {"ctrl+o", "next orchestrator"}}
	case modeGit:
		if m.git.confirm != nil {
			return yes("go ahead")
		}
		return [][2]string{{"enter", "do it"}, back, {"d", "changes"}, {"o", "chat"}, {"r", "refresh"}}
	case modeDiff:
		if m.diff.open != nil {
			return [][2]string{{"j/k", "scroll"}, {"h/l", "other file"}, back, {"r", "refresh"}}
		}
		scope := "uncommitted only"
		if m.diff.scope == dashDiffUncommitted {
			scope = "all changes"
		}
		return [][2]string{{"enter", "open"}, {"tab", scope}, back, {"r", "refresh"}}
	case modeArchive:
		switch m.archive.confirm {
		case archiveRestore:
			return yes("restore")
		case archiveDelete:
			return yes("delete for good")
		}
		return [][2]string{{"enter", "read chat"}, {"u", "restore"}, {"x", "delete"}, back, {"r", "refresh"}}
	case modeInbox:
		if m.inbox.clearing {
			return yes("clear all")
		}
		return [][2]string{{"enter", "open"}, {"x", "dismiss"}, {"X", "clear all"}, back, {"r", "refresh"}}
	case modeSettings:
		switch {
		case m.settings.saving:
			return [][2]string{{"", "Saving…"}}
		case m.settings.edit == editPick:
			return [][2]string{{"enter", "choose"}, cancel}
		case m.settings.edit == editText:
			return [][2]string{{"enter", "save"}, cancel}
		case m.settings.edit == editLines:
			return [][2]string{{"ctrl+s", "save"}, cancel}
		case m.settings.edit == editConfirm:
			return yes("turn on")
		case m.settings.nav:
			return [][2]string{{"enter", "open page"}, {"esc", "close"}}
		}
		return [][2]string{{"enter", "change"}, {"esc", "close"}, {"tab", "pages"}}
	}
	switch {
	case m.focus == paneProjects:
		enter := "sessions"
		if m.sidebarSession != "" || m.projectCursor > 0 && m.prefs.OpenOrchestrator {
			enter = "chat"
		}
		return [][2]string{{"enter", enter}, {"space", "workers"}, {"v", "orchestrator"}, {"n", "new worker"}, {"a", "add project"}, {"s", "settings"}, help}
	case m.detailOpen:
		return [][2]string{{"enter", "chat"}, back, {"d", "changes"}, {"p", "git"}, {"m", "message"}, {"x", "kill"}, help}
	}
	other := "board"
	if m.boardOn() {
		other = "list"
	}
	return [][2]string{{"enter", "open"}, {"o", "chat"}, {"b", other}, {"v", "orchestrator"}, {"p", "git"}, {"n", "new worker"}, {"/", "filter"}, help}
}

// dashKeys draws keys next to their dimmed labels, leaving out whole entries
// that do not fit. Help stays.
func dashKeys(w int, keys ...[2]string) string {
	keys = slices.Clone(keys)
	total := func() int {
		n := 3 * (len(keys) - 1)
		for _, k := range keys {
			n += ansi.StringWidth(strings.TrimSpace(k[0] + " " + k[1]))
		}
		return n
	}
	for len(keys) > 1 && total() > w {
		at := len(keys) - 1
		if keys[at][0] == "?" {
			at--
		}
		keys = slices.Delete(keys, at, at+1)
	}
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		if k[0] == "" {
			out = append(out, dashMuted.Render(k[1]))
			continue
		}
		out = append(out, k[0]+" "+dashMuted.Render(k[1]))
	}
	return strings.Join(out, "   ")
}

// dashDetailPRs lists a session's pull requests in columns. Only what blocks a
// pull request is coloured.
func dashDetailPRs(s dashSession, w int) []string {
	if len(s.PRList) == 0 {
		return nil
	}
	lines := []string{dashBold.Render("Pull requests")}
	for _, pr := range s.PRList {
		row := "  " + fitText(fmt.Sprintf("#%d", pr.Number), 7) + fitText(dashSentence(s.PRStates[pr.Number]), 9)
		if ci := dashCILabel(pr.CI); ci != "" {
			style := dashMuted
			if pr.CI == "failing" {
				style = lipgloss.NewStyle().Foreground(dashColorFailure)
			}
			row += style.Render(fitText("CI "+strings.ToLower(ci), 13))
		}
		if review := dashReviewLabel(pr.Review); review != "" {
			style := dashMuted
			if pr.Review == "changes_requested" {
				style = toneAttention.style()
			}
			row += style.Render(fitText(review, 20))
		}
		if pr.Threads != nil && *pr.Threads > 0 {
			row += fmt.Sprintf("%d unresolved", *pr.Threads)
		}
		lines = append(lines, fitLine(row, w))
		if u := dashClean(s.PRURLs[pr.Number]); u != "" {
			lines = append(lines, "  "+dashMuted.Render(fitText(u, max(w-2, 1))))
		}
	}
	return append(lines, "")
}

func dashFieldLabel(text string, active bool) string {
	if active {
		return dashBold.Render(text)
	}
	return dashMuted.Render(text)
}

// dashChoice renders a ←/→ picker value.
func dashChoice(value string, active bool) string {
	if active {
		return "  ‹ " + dashBold.Render(value) + " ›"
	}
	return "  " + value
}

func (m dashModel) renderAddProject(w int) []string {
	if m.addConfirmInit {
		path := strings.TrimSpace(m.addPath.Value())
		lines := []string{
			dashBold.Render(fitText("Initialize Git in "+path+"?", w)),
			"",
		}
		if problem := dashClean(m.addProblem); problem != "" {
			lines = append(lines, dashMuted.Render(fitText(problem, w)))
		}
		return append(lines,
			dashMuted.Render(fitText("This makes a first commit there, then adds the project.", w)))
	}
	lines := []string{
		dashBold.Render(fitText("Add project", w)),
		dashMuted.Render(fitText("Its orchestrator starts once it is added.", w)),
		"",
		dashFieldLabel("Source", m.addField == addFieldSource),
		dashChoice(m.addSource.label(), m.addField == addFieldSource),
		"",
	}
	if m.addSource == projectSourceClone {
		lines = append(lines,
			dashFieldLabel("Git URL", m.addField == addFieldURL),
			"  "+m.addURL.View(),
			"")
	}
	return append(lines,
		dashFieldLabel(m.addSource.pathLabel(), m.addField == addFieldPath),
		"  "+m.addPath.View())
}

func (m dashModel) renderNewChat(w int) []string {
	hint := "Starts a worker with this message."
	if m.newChatTarget == dashChatStandalone {
		hint = "Runs in its own folder, outside any project."
	}
	return append([]string{
		dashBold.Render(fitText("New chat", w)),
		dashMuted.Render(fitText(hint, w)),
		"",
		dashFieldLabel("Project", m.newChatField == chatFieldTarget),
		dashChoice(m.chatTargetLabel(m.newChatTarget), m.newChatField == chatFieldTarget),
		"",
		dashFieldLabel("Agent", m.newChatField == chatFieldAgent),
		"  " + m.newChatAgent.View(),
		"",
		dashFieldLabel("Message", m.newChatField == chatFieldMessage),
	}, strings.Split(m.newChatMessage.View(), "\n")...)
}
