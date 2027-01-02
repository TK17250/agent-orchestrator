package cli

import (
	"cmp"
	"context"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

// dashAskRowKind is what choosing a row of the answer panel does.
type dashAskRowKind int

const (
	askDecision dashAskRowKind = iota
	askOption
	askOwnWords
	askDecline
)

type dashAskRow struct {
	kind  dashAskRowKind
	label string
	// value is the option's answer, or the decision's id.
	value any
}

// dashAnswer resolves one approval or question.
type dashAnswer struct {
	Request    pendingRequest
	DecisionID string
	Action     string
	Content    map[string]any
}

// dashAnswerView is the panel over the chat's message box while the agent waits
// for an answer.
type dashAnswerView struct {
	requestID string
	// focused is set by tab alone: a request that appears while someone types
	// must not take the enter meant for a message.
	focused bool
	step    int
	cursor  int
	ticked  map[int]bool
	content map[string]any
	input   textinput.Model
	sending bool
	// done is the request answered last, hidden until the chat shows it so.
	done    string
	problem string
}

type dashAnsweredMsg struct {
	requestID string
	err       error
}

func (b httpDashBackend) Answer(ctx context.Context, a dashAnswer) error {
	if a.Request.Kind == "approval" {
		return b.c.resolveApproval(ctx, a.Request, a.DecisionID)
	}
	return b.c.resolveQuestion(ctx, a.Request, a.Action, a.Content)
}

func (b httpDashBackend) StopTurn(ctx context.Context, sessionID string) error {
	return b.c.postJSON(ctx, "sessions/"+url.PathEscape(sessionID)+"/stop-turn", struct{}{}, nil)
}

// openAsks are the requests the open chat still waits on.
func (m dashModel) openAsks() []pendingRequest {
	if m.answer.done == "" {
		return m.chat.Asks
	}
	return slices.DeleteFunc(slices.Clone(m.chat.Asks), func(r pendingRequest) bool { return r.RequestID == m.answer.done })
}

func (m dashModel) currentAsk() (pendingRequest, bool) {
	if asks := m.openAsks(); m.mode == modeChat && len(asks) > 0 {
		return asks[0], true
	}
	return pendingRequest{}, false
}

// syncAnswer starts the panel afresh when the chat waits on another request.
func (m *dashModel) syncAnswer() {
	ask, _ := m.currentAsk()
	if ask.RequestID == m.answer.requestID {
		return
	}
	if m.answer.focused {
		m.answer.input.Blur()
		m.chatCompose.Focus()
	}
	m.answer = dashAnswerView{requestID: ask.RequestID, done: m.answer.done, input: m.answer.input}
	m.answer.input.Reset()
}

// askQuestion is the question on screen, if the request asks any.
func (m dashModel) askQuestion(ask pendingRequest) (name string, field questionField, own string, total int) {
	names, ownWords := ask.Detail.questions()
	if ask.Kind == "approval" || m.answer.step >= len(names) {
		return "", questionField{}, "", len(names)
	}
	name = names[m.answer.step]
	return name, ask.Detail.Schema.Properties[name], ownWords[name], len(names)
}

func (m dashModel) askRows(ask pendingRequest) []dashAskRow {
	var rows []dashAskRow
	if ask.Kind == "approval" {
		for _, d := range ask.Detail.Decisions {
			rows = append(rows, dashAskRow{kind: askDecision, label: cmp.Or(dashClean(d.Label), dashSentence(d.ID)), value: d.ID})
		}
		return rows
	}
	name, field, own, _ := m.askQuestion(ask)
	for _, o := range field.options() {
		rows = append(rows, dashAskRow{kind: askOption, label: dashClean(o.Title), value: o.Const})
	}
	switch {
	case name == "":
		rows = append(rows, dashAskRow{kind: askOption, label: "Done"})
	case field.Type == "boolean":
		rows = append(rows, dashAskRow{kind: askOption, label: "Yes", value: true}, dashAskRow{kind: askOption, label: "No", value: false})
	case own != "", len(rows) == 0:
		rows = append(rows, dashAskRow{kind: askOwnWords})
	}
	return append(rows, dashAskRow{kind: askDecline, label: "Decline to answer"})
}

func (m dashModel) onOwnWords(rows []dashAskRow) bool {
	return m.answer.cursor < len(rows) && rows[m.answer.cursor].kind == askOwnWords
}

func (m dashModel) focusAnswer(on bool) (dashModel, tea.Cmd) {
	ask, ok := m.currentAsk()
	if !ok || m.answer.sending {
		return m, nil
	}
	m.answer.focused = on
	if on {
		m.chatCompose.Blur()
		m.flash = ""
		cmd := m.focusOwnWords(m.askRows(ask))
		return m, cmd
	}
	m.answer.input.Blur()
	focus := m.chatCompose.Focus()
	return m, focus
}

func (m *dashModel) focusOwnWords(rows []dashAskRow) tea.Cmd {
	if m.onOwnWords(rows) {
		return m.answer.input.Focus()
	}
	m.answer.input.Blur()
	return nil
}

func (m dashModel) handleAnswerKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	ask, ok := m.currentAsk()
	if !ok {
		return m.focusAnswer(false)
	}
	rows := m.askRows(ask)
	typing := m.onOwnWords(rows)
	_, field, _, _ := m.askQuestion(ask)
	switch name := msg.String(); {
	case name == "esc" || name == "tab":
		return m.focusAnswer(false)
	case name == "down" || name == "j" && !typing:
		m.answer.cursor = min(m.answer.cursor+1, max(len(rows)-1, 0))
		cmd := m.focusOwnWords(rows)
		return m, cmd
	case name == "up" || name == "k" && !typing:
		m.answer.cursor = max(m.answer.cursor-1, 0)
		cmd := m.focusOwnWords(rows)
		return m, cmd
	case name == "enter" && m.answer.cursor < len(rows):
		return m.chooseAnswer(ask, rows)
	case name == "space" && !typing:
		if field.Type == "array" && m.answer.cursor < len(rows) && rows[m.answer.cursor].kind == askOption {
			ticked := map[int]bool{m.answer.cursor: !m.answer.ticked[m.answer.cursor]}
			for i, on := range m.answer.ticked {
				if i != m.answer.cursor {
					ticked[i] = on
				}
			}
			m.answer.ticked = ticked
		}
		return m, nil
	}
	if !typing {
		return m, nil
	}
	m.answer.problem = ""
	var cmd tea.Cmd
	m.answer.input, cmd = m.answer.input.Update(msg)
	return m, cmd
}

// chooseAnswer takes the row under the cursor, then asks the next question or
// sends the answers.
func (m dashModel) chooseAnswer(ask pendingRequest, rows []dashAskRow) (tea.Model, tea.Cmd) {
	row := rows[m.answer.cursor]
	switch row.kind {
	case askDecision:
		id, _ := row.value.(string)
		return m.sendAnswer(dashAnswer{Request: ask, DecisionID: id})
	case askDecline:
		return m.sendAnswer(dashAnswer{Request: ask, Action: "decline"})
	}
	name, field, own, total := m.askQuestion(ask)
	content := map[string]any{}
	for k, v := range m.answer.content {
		content[k] = v
	}
	var ticked []any
	if field.Type == "array" {
		for i, r := range rows {
			if r.kind == askOption && m.answer.ticked[i] {
				ticked = append(ticked, r.value)
			}
		}
	}
	text := strings.TrimSpace(m.answer.input.Value())
	switch {
	case name == "":
	case row.kind == askOwnWords:
		if text == "" {
			m.answer.problem = "Write an answer first"
			return m, nil
		}
		var value any = text
		if own == "" && (field.Type == "number" || field.Type == "integer") {
			number, err := strconv.ParseFloat(text, 64)
			if err != nil {
				m.answer.problem = "Answer with a number"
				return m, nil
			}
			value = number
		}
		content[cmp.Or(own, name)] = value
		if len(ticked) > 0 {
			content[name] = ticked
		}
	case field.Type == "array":
		if len(ticked) == 0 {
			ticked = []any{row.value}
		}
		content[name] = ticked
	default:
		content[name] = row.value
	}
	if m.answer.step+1 < total {
		m.answer.content, m.answer.ticked = content, nil
		m.answer.step++
		m.answer.cursor, m.answer.problem = 0, ""
		m.answer.input.Reset()
		cmd := m.focusOwnWords(m.askRows(ask))
		return m, cmd
	}
	if name == "" {
		content = nil
	}
	return m.sendAnswer(dashAnswer{Request: ask, Action: "accept", Content: content})
}

func (m dashModel) sendAnswer(a dashAnswer) (tea.Model, tea.Cmd) {
	if m.daemonDown {
		m.setFlash("The daemon is not reachable", true)
		return m, nil
	}
	if m.answer.sending {
		return m, nil
	}
	m.answer.sending, m.answer.problem = true, ""
	backend, ctx := m.backend, m.ctx
	return m, func() tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, commandTimeout)
		defer cancel()
		return dashAnsweredMsg{requestID: a.Request.RequestID, err: backend.Answer(ctx, a)}
	}
}

func (m dashModel) applyAnswered(msg dashAnsweredMsg) (tea.Model, tea.Cmd) {
	if msg.requestID != m.answer.requestID {
		if msg.err != nil {
			m.setFlash("The answer was not sent: "+msg.err.Error(), true)
		}
		return m, nil
	}
	m.answer.sending = false
	cmd := m.startChatFetch()
	if msg.err != nil {
		m.answer.problem = "Not sent: " + msg.err.Error()
		return m, cmd
	}
	m.answer.done = msg.requestID
	m.setFlash("Answer sent", false)
	return m, cmd
}

// chatWorking reports whether the open chat has a turn to stop.
func (m dashModel) chatWorking() bool {
	s, _ := m.chatSession()
	return m.chat.busy() || s.Activity.State == "active" || len(m.openAsks()) > 0
}

func (m dashModel) stopTurn() (tea.Model, tea.Cmd) {
	if !m.chatWorking() {
		m.setFlash("The agent is not working on anything", false)
		return m, nil
	}
	m, blocked := m.actionBlocked()
	if blocked {
		return m, nil
	}
	m.busy = "Stopping…"
	backend, ctx, id := m.backend, m.ctx, m.chat.SessionID
	m.chatStale = true
	return m, func() tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, commandTimeout)
		defer cancel()
		if err := backend.StopTurn(ctx, id); err != nil {
			return dashActionMsg{err: err}
		}
		return dashActionMsg{text: "Asked the agent to stop"}
	}
}

// answerLines draws the answer panel, nothing while the agent waits for none.
func (m dashModel) answerLines(w int) []string {
	ask, ok := m.currentAsk()
	if !ok {
		return nil
	}
	room := max(m.mainHeight()-dashChatHead-dashChatBarLines-dashChatComposeHeight-3, 4)
	name, field, _, total := m.askQuestion(ask)
	title := "Needs your approval"
	if ask.Kind != "approval" {
		title = "Asks you"
		if total > 1 {
			title += fmt.Sprintf(", %d of %d", m.answer.step+1, total)
		}
	}
	if ask.SessionID != m.chat.SessionID {
		title = "Its subagent: " + strings.ToLower(title[:1]) + title[1:]
	}
	if n := len(m.openAsks()); n > 1 {
		title += fmt.Sprintf("   1 of %d requests", n)
	}
	head := []string{lipgloss.NewStyle().Foreground(dashColorNeedsYou).Bold(true).Render(fitText("▲ "+title, w))}

	var text []string
	switch ask.Kind {
	case "approval":
		text = append(text, dashWrapBlock(ask.Summary, w, "  ")...)
		if strings.TrimSpace(ask.Detail.Command) != strings.TrimSpace(ask.Summary) {
			text = append(text, dashWrapBlock(ask.Detail.Command, w, "  ")...)
		}
	default:
		question := cmp.Or(field.Description, field.Title)
		if message := cmp.Or(ask.Detail.Message, ask.Summary); name == "" || message != question && m.answer.step == 0 {
			text = append(text, dashWrapBlock(message, w, "  ")...)
		}
		text = append(text, dashWrapBlock(question, w, "  ")...)
		text = append(text, dashWrapBlock(ask.Detail.URL, w, "  ")...)
	}

	rows, keep := m.askRows(ask), m.answer.cursor
	options := make([]string, 0, len(rows))
	for i, row := range rows {
		cursor, style := "  ", dashPlain
		if m.answer.focused && i == m.answer.cursor {
			cursor, style = "› ", dashBold.Background(dashColorSelected)
		}
		label := row.label
		if row.kind == askOwnWords {
			if m.answer.focused && i == m.answer.cursor {
				options = append(options, fitLine("  › "+m.answer.input.View(), w))
				continue
			}
			label = cmp.Or(dashClean(m.answer.input.Value()), "Answer in your own words")
		}
		if field.Type == "array" && row.kind == askOption {
			box := "[ ] "
			if m.answer.ticked[i] {
				box = "[x] "
			}
			label = box + label
		}
		options = append(options, "  "+style.Render(fitText(cursor+label, max(w-2, 1))))
	}
	if len(ask.Detail.Decisions) == 0 && ask.Kind == "approval" {
		options = append(options, dashMuted.Render(fitText("  Answer this one in the desktop app.", w)))
	}
	options = clipLines(options, max(room/2, 1), keep)
	if left := max(room-len(options), 1); len(text) > left {
		cut := len(text) - left + 1
		text = append(text[:left-1:left-1], lipgloss.NewStyle().Foreground(dashColorNeedsYou).Render(
			fitText(fmt.Sprintf("  %d more lines do not fit. Make the window taller to read them.", cut), w)))
	}
	note := ""
	switch {
	case m.answer.sending:
		note = dashMuted.Render("  Sending…")
	case m.answer.problem != "":
		note = lipgloss.NewStyle().Foreground(dashColorFailure).Render(fitText("  "+dashClean(m.answer.problem), w))
	case !m.answer.focused:
		note = dashMuted.Render(fitText("  Press tab to answer", w))
	}
	return slices.Concat(head, text, options, []string{note})
}
