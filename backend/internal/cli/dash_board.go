package cli

import (
	"cmp"
	"fmt"
	"regexp"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// dashLanes are the desktop board's lanes, in its order.
var dashLanes = []string{"building", "validating", "needs_review", "ready"}

const (
	dashLaneMinWidth = 24
	// dashLaneGap is the divider between two lanes, with a space on each side.
	dashLaneGap = 3
)

func dashIsBot(s dashSession) bool {
	return s.Kind == "bot" || s.BotWorker
}

// dashOnBoard mirrors the sessions the desktop's SessionsBoard shows: live
// workers that are not a bot's.
func dashOnBoard(s dashSession) bool {
	archived := s.KanbanColumn == "archive" || s.IsTerminated || s.Status == "terminated"
	return s.Kind != "orchestrator" && !dashIsBot(s) && !s.NeedsResume && !archived
}

// dashLane is the lane a session's card is in: the daemon's column, with the
// desktop's fallback (toKanbanColumn) for a daemon that sends none.
func dashLane(s dashSession) string {
	if s.Status == "no_signal" || s.DisplayStatus == "No signal" {
		return "building"
	}
	if slices.Contains(dashLanes, s.KanbanColumn) {
		return s.KanbanColumn
	}
	switch s.Status {
	case "merged", "approved", "mergeable":
		return "ready"
	case "review_pending", "pr_open", "draft":
		return "validating"
	case "working", "idle":
		return "building"
	}
	return "needs_review"
}

// dashCardNeedsAttention mirrors boardSessionNeedsAttention in SessionsBoardView.tsx.
func dashCardNeedsAttention(s dashSession) bool {
	if s.StatusReadiness != "" && s.StatusReadiness != "ready" {
		return false
	}
	switch s.DisplayStatus {
	case "Blocked", "Needs input", "CI failing", "Merge conflicts", "Changes requested":
		return true
	case "":
		return s.Activity.State == "blocked" || slices.Contains([]string{"needs_input", "exited", "no_signal", "ci_failed", "changes_requested", "commented", "unknown"}, s.Status)
	}
	return false
}

// dashSortBoard orders cards lane by lane, what needs a person first, then the
// most recently updated.
func dashSortBoard(sessions []dashSession) {
	attention := func(s dashSession) int {
		if dashCardNeedsAttention(s) {
			return 0
		}
		return 1
	}
	slices.SortStableFunc(sessions, func(a, b dashSession) int {
		return cmp.Or(
			cmp.Compare(slices.Index(dashLanes, dashLane(a)), slices.Index(dashLanes, dashLane(b))),
			cmp.Compare(attention(a), attention(b)),
			b.UpdatedAt.Compare(a.UpdatedAt),
		)
	})
}

// dashMixOrder is session-pr-mix.ts's BUCKET_ORDER, by display status.
var dashMixOrder = []string{"CI failing", "Merge conflicts", "Changes requested", "Awaiting review", "Draft", "Waiting on base PR", "Approved", "Mergeable"}

func dashMixBucket(pr sessionPRDTO) string {
	switch {
	case pr.State == "merged" || pr.State == "closed":
		return ""
	case pr.State == "draft":
		return "Draft"
	case pr.CI == "failing":
		return "CI failing"
	case pr.Mergeability == "conflicting":
		return "Merge conflicts"
	case pr.Review == "changes_requested":
		return "Changes requested"
	case pr.Review != "approved" && pr.Mergeability != "mergeable":
		return "Awaiting review"
	case pr.StackParent != 0:
		return "Waiting on base PR"
	case pr.Mergeability == "mergeable":
		return "Mergeable"
	}
	return "Approved"
}

// dashPRMix mirrors sessionPRMix: how a session's other pull requests stand
// when they do not all agree with the one its status speaks for.
func dashPRMix(s dashSession) (lead, detail string) {
	type group struct {
		bucket        string
		count, parent int
	}
	var groups []group
	merged := 0
	for _, pr := range s.PRs {
		if pr.State == "merged" {
			merged++
		}
		g := group{bucket: dashMixBucket(pr), count: 1}
		if g.bucket == "" {
			continue
		}
		if g.bucket == "Waiting on base PR" {
			g.parent = pr.StackParent
		}
		if at := slices.IndexFunc(groups, func(o group) bool { return o.bucket == g.bucket && o.parent == g.parent }); at >= 0 {
			groups[at].count++
			continue
		}
		groups = append(groups, g)
	}
	slices.SortStableFunc(groups, func(a, b group) int {
		return cmp.Or(cmp.Compare(slices.Index(dashMixOrder, a.bucket), slices.Index(dashMixOrder, b.bucket)), cmp.Compare(a.parent, b.parent))
	})
	at := slices.IndexFunc(groups, func(g group) bool { return g.bucket == s.DisplayStatus })
	if at < 0 || len(groups) == 1 && merged == 0 {
		return "", ""
	}
	phrase := func(g group) string {
		switch g.bucket {
		case "CI failing":
			return fmt.Sprintf("%d with CI failing", g.count)
		case "Merge conflicts":
			return fmt.Sprintf("%d with merge conflicts", g.count)
		case "Changes requested":
			return fmt.Sprintf("%d with changes requested", g.count)
		case "Draft":
			return fmt.Sprintf("%d draft%s", g.count, pluralS(g.count))
		case "Waiting on base PR":
			return fmt.Sprintf("%d waiting on #%d", g.count, g.parent)
		}
		return fmt.Sprintf("%d %s", g.count, strings.ToLower(g.bucket))
	}
	if groups[at].count > 1 {
		lead = phrase(groups[at])
	}
	var rest []string
	for i, g := range groups {
		if i != at {
			rest = append(rest, phrase(g))
		}
	}
	if merged > 0 {
		rest = append(rest, fmt.Sprintf("%d merged", merged))
	}
	return lead, strings.Join(rest, ", ")
}

func dashCardStatus(s dashSession) (text, detail string, style lipgloss.Style) {
	switch s.StatusReadiness {
	case "checking":
		return "Checking…", "", dashMuted
	case "unavailable":
		return "Unable to verify", "", dashMuted
	}
	lead, detail := dashPRMix(s)
	text = cmp.Or(lead, dashStatusText(s))
	switch {
	case dashCardNeedsAttention(s):
		style = lipgloss.NewStyle().Foreground(dashColorNeedsYou)
	case s.DisplayStatus == "Closed without merge":
		style = lipgloss.NewStyle().Foreground(dashColorFailure)
	case s.DisplayStatus == "Merged":
		style = lipgloss.NewStyle().Foreground(dashColorMerged)
	case s.DisplayStatus == "Mergeable" || s.DisplayStatus == "" && s.Status == "mergeable":
		style = lipgloss.NewStyle().Foreground(dashColorReady)
	default:
		style = dashLaneColor(dashLane(s))
	}
	return text, detail, style
}

var (
	dashBranchPrefix  = regexp.MustCompile(`^(feat|fix|chore|refactor|session)/`)
	dashSessionBranch = regexp.MustCompile(`^(?:ao|orchestrator)/([^/]+)/(.+)$`)
	dashNotWord       = regexp.MustCompile(`[^a-z0-9]+`)
)

func dashSameLabel(a, b string) bool {
	normal := func(v string) string {
		return dashNotWord.ReplaceAllString(dashBranchPrefix.ReplaceAllString(strings.ToLower(v), ""), "")
	}
	return normal(a) == normal(b)
}

// dashBranchTopic mirrors branchTopic in packages/product-ui, for both branch
// namespaces Orchestrator has used.
func dashBranchTopic(branch string) string {
	branch = dashClean(branch)
	parts := dashSessionBranch.FindStringSubmatch(branch)
	switch {
	case parts == nil:
		return branch
	case parts[2] == "root":
		return parts[1]
	}
	return parts[2]
}

func (m dashModel) boardOn() bool { return m.prefs.Board }

func (m dashModel) toggleBoard() dashModel {
	m.prefs.Board = !m.prefs.Board
	m.savePrefs()
	m.detailOpen = false
	m.focus = paneSessions
	m.sidebarSession = ""
	m.ensureSelection()
	return m
}

func (m dashModel) boardLanes() [][]dashSession {
	lanes := make([][]dashSession, len(dashLanes))
	for _, s := range m.visibleSessions() {
		at := slices.Index(dashLanes, dashLane(s))
		lanes[at] = append(lanes[at], s)
	}
	return lanes
}

// boardPlace is the selected card's lane and position.
func (m dashModel) boardPlace(lanes [][]dashSession) (lane, card int) {
	for i, cards := range lanes {
		if at := slices.IndexFunc(cards, func(s dashSession) bool { return s.ID == m.selectedID }); at >= 0 {
			return i, at
		}
	}
	return 0, -1
}

// moveBoard handles the arrow keys on the board and reports whether it did.
func (m dashModel) moveBoard(keyName string) (tea.Model, bool) {
	lanes := m.boardLanes()
	lane, card := m.boardPlace(lanes)
	step := 0
	switch keyName {
	case "j", "down":
		card++
	case "k", "up":
		card--
	case "g", "home":
		card = 0
	case "G", "end":
		card = len(lanes[lane]) - 1
	case "h", "left":
		step = -1
	case "l", "right":
		step = 1
	default:
		return m, false
	}
	if step != 0 {
		next := lane + step
		for next >= 0 && next < len(lanes) && len(lanes[next]) == 0 {
			next += step
		}
		switch {
		case next < 0:
			m.focus = paneProjects
			return m, true
		case next == len(lanes):
			return m, true
		}
		lane = next
	}
	m.sidebarSession = ""
	if cards := lanes[lane]; len(cards) > 0 {
		m.selectedID = cards[clampInt(card, 0, len(cards)-1)].ID
	}
	return m, true
}

func (m dashModel) renderBoard(w, h int) []string {
	var lines []string
	if q := strings.TrimSpace(m.filter.Value()); q != "" && m.mode != modeFilter {
		lines = append(lines, dashFilterNote(q, w))
	}
	if projects := m.projects(); m.projectCursor > 0 && m.projectCursor <= len(projects) {
		if orch, ok := m.projectOrchestrator(projects[m.projectCursor-1].ID); ok {
			tone := dashIndicator(orch)
			lines = append(lines, "Orchestrator   "+tone.style().Render(fitText(dashStatusText(orch), max(w-15, 0))))
		}
	}
	lanes := m.boardLanes()
	selLane, selCard := m.boardPlace(lanes)
	shown := clampInt((w+dashLaneGap)/(dashLaneMinWidth+dashLaneGap), 1, len(lanes))
	first := max(selLane-shown+1, 0)
	if shown < len(lanes) {
		var hidden []string
		for i, id := range dashLanes {
			if i < first || i >= first+shown {
				hidden = append(hidden, fmt.Sprintf("%s %d", dashLaneLabel(id), len(lanes[i])))
			}
		}
		lines = append(lines, dashMuted.Render(fitText("  "+strings.Join(hidden, "   "), w)))
	}
	if len(lines) > 0 {
		lines = append(lines, "")
	}
	laneW := (w - dashLaneGap*(shown-1)) / shown
	bodyH := max(h-len(lines), 3)
	columns := make([][]string, 0, shown)
	for i := first; i < first+shown; i++ {
		card := -1
		if i == selLane {
			card = selCard
		}
		columns = append(columns, m.renderLane(dashLanes[i], lanes[i], card, laneW, bodyH))
	}
	divider := dashEdge.Render(" │ ")
	for y := range bodyH {
		if y == dashLaneHead-1 {
			rules := make([]string, len(columns))
			for i := range rules {
				rules[i] = strings.Repeat("─", laneW)
			}
			lines = append(lines, dashEdge.Render(strings.Join(rules, "─┼─")))
			continue
		}
		cells := make([]string, len(columns))
		for i, column := range columns {
			if y < len(column) {
				cells[i] = column[y]
			}
			cells[i] = fitLine(cells[i], laneW)
		}
		lines = append(lines, strings.Join(cells, divider))
	}
	return lines
}

// dashLaneHead is a lane's name and the rule under it.
const dashLaneHead = 2

func (m dashModel) renderLane(lane string, cards []dashSession, selected, w, h int) []string {
	lines := make([]string, 0, h)
	lines = append(lines, " "+dashLaneColor(lane).Bold(true).Render(dashLaneLabel(lane))+"  "+dashMuted.Render(fmt.Sprint(len(cards))), "")
	if len(cards) == 0 {
		return lines
	}
	h -= len(lines)
	drawn := make(map[int][]string)
	card := func(i int) []string {
		if drawn[i] == nil {
			drawn[i] = m.renderCard(cards[i], i == selected, w)
		}
		return drawn[i]
	}
	first, last := laneWindow(len(cards), selected, h, card)
	if first > 0 || last < len(cards) {
		first, last = laneWindow(len(cards), selected, h-1, card)
	}
	for i := first; i < last; i++ {
		lines = append(lines, card(i)...)
	}
	var hidden []string
	if first > 0 {
		hidden = append(hidden, fmt.Sprintf("%d above", first))
	}
	if n := len(cards) - last; n > 0 {
		hidden = append(hidden, fmt.Sprintf("%d more", n))
	}
	if len(hidden) > 0 {
		lines = append(lines[:min(len(lines), h+dashLaneHead-1)], dashMuted.Render("  "+strings.Join(hidden, ", ")))
	}
	return lines
}

// laneWindow picks the whole cards that fit in h lines with the selected one
// among them. It draws only those, so a long lane costs no more than a short one.
func laneWindow(count, selected, h int, card func(int) []string) (first, last int) {
	first = max(selected, 0)
	last = first + 1
	used := len(card(first))
	for first > 0 && used+len(card(first-1)) <= h {
		first--
		used += len(card(first))
	}
	for last < count && used+len(card(last)) <= h {
		used += len(card(last))
		last++
	}
	return first, last
}

// renderCard draws one task as a box. The selected one has a heavy edge, so it
// stands out without colour too.
func (m dashModel) renderCard(s dashSession, selected bool, w int) []string {
	status, detail, statusStyle := dashCardStatus(s)
	highlight := selected && m.focus == paneSessions && m.mode == modeBrowse
	paint := func(text string, st lipgloss.Style) string {
		if highlight {
			st = st.Background(dashColorSelected)
		}
		return st.Render(text)
	}
	box, edge, titleStyle := lipgloss.RoundedBorder(), dashEdge, dashPlain
	if selected {
		box, edge, titleStyle = lipgloss.ThickBorder(), lipgloss.NewStyle().Foreground(dashColorAccent), dashBold
	}
	inner := max(w-4, 1)
	side, pad := edge.Render(box.Left), paint(" ", dashPlain)
	lines := []string{edge.Render(box.TopLeft + strings.Repeat(box.Top, inner+2) + box.TopRight)}
	row := func(content string) { lines = append(lines, side+pad+content+pad+side) }
	title := strings.Split(ansi.Wrap(dashSessionTitle(s), inner, ""), "\n")
	if len(title) > 2 {
		title = []string{title[0], strings.Join(title[1:], " ")}
	}
	for _, part := range title {
		row(paint(fitText(part, inner), titleStyle))
	}
	age := strings.TrimSuffix(sessionAge(m.now(), s.UpdatedAt), " ago")
	statusW := max(inner-ansi.StringWidth(age)-1, 1)
	row(paint(fitText(status, statusW), statusStyle) + paint(" "+age, dashMuted))
	if detail != "" {
		row(paint(fitText(detail, inner), dashMuted))
	}
	facts := []string{}
	if s.Harness != "" {
		facts = append(facts, dashClean(s.Harness))
	}
	if topic := dashBranchTopic(s.Branch); topic != "" && !dashSameLabel(topic, dashSessionTitle(s)) && !dashSameLabel(topic, s.ID) {
		facts = append(facts, topic)
	}
	if s.IssueID != "" {
		facts = append(facts, dashClean(s.IssueID))
	}
	if len(facts) > 0 {
		row(paint(fitText(strings.Join(facts, "  "), inner), dashMuted))
	}
	if prs := dashCardPRs(s); prs != "" {
		row(paint(fitText(prs, inner), dashMuted))
	}
	return append(lines, edge.Render(box.BottomLeft+strings.Repeat(box.Bottom, inner+2)+box.BottomRight))
}

// dashCardPRs lists a card's pull requests by state, with open review threads.
func dashCardPRs(s dashSession) string {
	threads := map[int]int{}
	for _, pr := range s.PRList {
		if pr.Threads != nil {
			threads[pr.Number] = *pr.Threads
		}
	}
	var out []string
	for _, state := range []string{"open", "draft", "merged", "closed"} {
		var numbers []string
		for _, pr := range s.PRs {
			if pr.State != state {
				continue
			}
			number := fmt.Sprintf("#%d", pr.Number)
			if n := threads[pr.Number]; n > 0 {
				number += fmt.Sprintf(" (%d comment%s)", n, pluralS(n))
			}
			numbers = append(numbers, number)
		}
		if len(numbers) > 0 {
			out = append(out, dashSentence(state)+" "+strings.Join(numbers, " "))
		}
	}
	return strings.Join(out, "  ")
}
