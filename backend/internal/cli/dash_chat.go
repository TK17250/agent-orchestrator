package cli

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/google/uuid"
)

const (
	// dashChatLimit is how many transcript rows the chat view reads.
	dashChatLimit = 120
	// dashOutputLimit is the least command output the daemon sends; the chat
	// shows none of it.
	dashOutputLimit = 64
	// dashChatTurns is how many turns a terminal session's chat view reads.
	dashChatTurns = 10
	// dashChatPollBusy refreshes a chat while the agent is answering, so
	// streamed text shows up without waiting for a change event.
	dashChatPollBusy = time.Second
	// dashChatPollIdle is the chat's safety-net refresh.
	dashChatPollIdle = 5 * time.Second
	// The same while saving resources, and in a background terminal.
	dashChatPollBusySaving = 2 * time.Second
	dashChatPollIdleSaving = 10 * time.Second
	dashChatPollBackground = 15 * time.Second
	dashChatComposeHeight  = 3
)

// dashTerminalNoteLines is the note above a terminal session's turns.
const dashTerminalNoteLines = 3

// dashEntryError is the row dash adds after a turn that failed.
const dashEntryError = "error"

// dashChatEntry is one transcript row: a message, an agent activity, or a
// turn's error.
type dashChatEntry struct {
	Kind              string `json:"kind"`
	ID                string `json:"id"`
	TurnID            string `json:"turnId,omitempty"`
	Sequence          int64  `json:"sequence"`
	Role              string `json:"role,omitempty"`
	Origin            string `json:"origin,omitempty"`
	Text              string `json:"text,omitempty"`
	SenderDisplayName string `json:"senderDisplayName,omitempty"`
	Streaming         bool   `json:"streaming,omitempty"`
	Continuation      bool   `json:"continuation,omitempty"`
	ActivityKind      string `json:"activityKind,omitempty"`
	Status            string `json:"status,omitempty"`
	Summary           string `json:"summary,omitempty"`
	Detail            struct {
		Message string `json:"message,omitempty"`
	} `json:"detail,omitzero"`
}

// dashConversation is the chat view's read of GET /sessions/{id}/conversation.
type dashConversation struct {
	SessionID string
	// Mode is "chat", or "tui" for a session that runs in a terminal and has
	// no durable transcript.
	Mode       string
	Harness    string
	Controller string
	// Entries are oldest first.
	Entries       []dashChatEntry
	HasMoreBefore bool
	// Asks are the approvals and questions it waits on, oldest first.
	Asks []pendingRequest
}

func (c dashConversation) busy() bool {
	if c.Controller == "busy" || c.Controller == "connecting" {
		return true
	}
	for _, e := range c.Entries {
		if e.Streaming || (e.Kind == "activity" && e.Status == "running") {
			return true
		}
	}
	return false
}

// Conversation reads a session's chat the way the desktop chat pane does.
func (b httpDashBackend) Conversation(ctx context.Context, sessionID string, waiting bool) (dashConversation, error) {
	conv, err := b.conversation(ctx, sessionID, dashChatLimit)
	if err == nil && waiting && len(conv.Asks) == 0 && conv.Mode != sessionModeTUI {
		// The chat is worth showing without what its subagents ask.
		conv.Asks, _ = b.c.subagentRequests(ctx, sessionID)
	}
	return conv, err
}

func (b httpDashBackend) conversation(ctx context.Context, sessionID string, limit int) (dashConversation, error) {
	conv := dashConversation{SessionID: sessionID}
	var snap struct {
		Mode          string            `json:"mode"`
		Harness       string            `json:"harness"`
		Controller    string            `json:"controller"`
		HasMoreBefore bool              `json:"hasMoreBefore"`
		Messages      []json.RawMessage `json:"messages"`
		Activities    []json.RawMessage `json:"activities"`
		Turns         []struct {
			ID           string `json:"id"`
			ErrorMessage string `json:"errorMessage"`
		} `json:"turns"`
	}
	params := url.Values{"limit": {strconv.Itoa(limit)}, "outputLimit": {strconv.Itoa(dashOutputLimit)}}
	err := b.c.getJSON(ctx, apiPath("sessions/"+url.PathEscape(sessionID)+"/conversation", params), &snap)
	var apiErr apiResponseError
	if errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusConflict && apiErr.ErrorBody.Code == "SESSION_MODE_MISMATCH" {
		return b.terminalConversation(ctx, conv)
	}
	if err != nil {
		return conv, err
	}
	conv.Mode = cmp.Or(snap.Mode, "chat")
	conv.Harness = snap.Harness
	conv.Controller = snap.Controller
	conv.HasMoreBefore = snap.HasMoreBefore
	for _, raw := range append(snap.Messages, snap.Activities...) {
		var e dashChatEntry
		if json.Unmarshal(raw, &e) != nil || e.Kind == "" {
			continue
		}
		conv.Entries = append(conv.Entries, e)
		var ask pendingRequest
		if e.Status == "pending" && (e.ActivityKind == "approval" || e.ActivityKind == "user_input") &&
			json.Unmarshal(raw, &ask) == nil && ask.RequestID != "" {
			ask.SessionID = sessionID
			conv.Asks = append(conv.Asks, ask)
		}
	}
	for _, turn := range snap.Turns {
		last := int64(-1)
		for _, e := range conv.Entries {
			if e.TurnID == turn.ID {
				last = max(last, e.Sequence)
			}
		}
		if turn.ErrorMessage != "" && last >= 0 {
			conv.Entries = append(conv.Entries, dashChatEntry{Kind: dashEntryError, Sequence: last, Text: turn.ErrorMessage})
		}
	}
	sort.SliceStable(conv.Entries, func(i, j int) bool { return conv.Entries[i].Sequence < conv.Entries[j].Sequence })
	return conv, nil
}

// terminalConversation shows a terminal session's recent turns, the only
// durable record of what was said in it.
func (b httpDashBackend) terminalConversation(ctx context.Context, conv dashConversation) (dashConversation, error) {
	conv.Mode = sessionModeTUI
	var history sessionHistoryResponse
	query := url.Values{"offset": {"0"}, "limit": {strconv.Itoa(dashChatTurns)}}
	if err := b.c.getJSON(ctx, "sessions/"+url.PathEscape(conv.SessionID)+"/history?"+query.Encode(), &history); err != nil {
		if errors.Is(err, errDaemonUnavailable) {
			return conv, err
		}
		// The session still takes messages without its history.
		return conv, nil
	}
	conv.HasMoreBefore = history.Total > len(history.Turns)
	for _, turn := range slices.Backward(history.Turns) {
		if turn.UserRequest != "" {
			conv.Entries = append(conv.Entries, dashChatEntry{Kind: "message", Role: "user", SenderDisplayName: "Prompt", Text: turn.UserRequest})
		}
		if turn.AgentResponse != "" {
			conv.Entries = append(conv.Entries, dashChatEntry{Kind: "message", Role: "assistant", Text: turn.AgentResponse})
		}
	}
	return conv, nil
}

// SendChat posts a person's message to a chat session, as the desktop
// composer does (POST /sessions/{id}/conversation/messages).
func (b httpDashBackend) SendChat(ctx context.Context, sessionID, text string) error {
	body := struct {
		Text            string `json:"text"`
		ClientMessageID string `json:"clientMessageId"`
	}{Text: text, ClientMessageID: "ao-dash-" + uuid.NewString()}
	path := "sessions/" + url.PathEscape(sessionID) + "/conversation/messages"
	return b.sendWaking(ctx, sessionID, func() error {
		return b.c.retryWhileCode(ctx, []string{"CHAT_INTERFACE_TRANSITION"}, func() error {
			return b.c.postJSON(ctx, path, body, nil)
		})
	})
}

// sendWaking sends, first starting the session's agent again if it had exited,
// which the desktop app does when it opens the session.
func (b httpDashBackend) sendWaking(ctx context.Context, sessionID string, send func() error) error {
	stopped := []string{"CHAT_CONTROLLER_NOT_READY", "AGENT_EXITED"}
	err := send()
	if !slices.Contains(stopped, dashErrorCode(err)) {
		return err
	}
	err = b.c.postSetupJSON(ctx, "sessions/"+url.PathEscape(sessionID)+"/resume-agent", struct{}{}, nil)
	if err != nil && !slices.Contains([]string{"AGENT_NOT_EXITED", "AGENT_RESUME_IN_PROGRESS"}, dashErrorCode(err)) {
		return fmt.Errorf("could not start the agent again: %w", err)
	}
	return b.c.retryWhileCode(ctx, stopped, send)
}

func dashErrorCode(err error) string {
	var apiErr apiResponseError
	if errors.As(err, &apiErr) {
		return apiErr.ErrorBody.Code
	}
	return ""
}

type (
	dashChatMsg struct {
		conv dashConversation
		err  error
	}
	dashChatSentMsg struct {
		sessionID string
		text      string
		err       error
	}
)

// openChat shows the chat view for a session and reads its transcript.
func (m dashModel) openChat(sessionID string) (dashModel, tea.Cmd) {
	if sessionID == "" {
		return m, nil
	}
	if m.mode != modeChat {
		m.chatFromSidebar = m.mode == modeBrowse && m.focus == paneProjects
	}
	if m.mode != modeChat && m.mode != modeGit {
		m.chatFromOverview = m.mode == modeOrchestrator
		m.chatReturn = m.mode
	}
	m.mode = modeChat
	if m.chat.SessionID != sessionID {
		if m.chatDrafts == nil {
			m.chatDrafts = map[string]string{}
		}
		m.chatDrafts[m.chat.SessionID] = m.chatCompose.Value()
		m.chat = dashConversation{SessionID: sessionID}
		m.chatLoaded = false
		m.chatErr = nil
		m.chatSendErr = nil
		m.chatPending = ""
		m.chatSending = false
		m.chatCompose.Reset()
		m.chatCompose.SetValue(m.chatDrafts[sessionID])
	}
	m.chatTop = nil
	m.detailOpen = false
	// The chat belongs to a session: the board comes back on the sessions pane.
	m.focus = paneSessions
	focusCmd := m.chatCompose.Focus()
	return m, tea.Batch(focusCmd, m.startChatFetch())
}

func (m dashModel) beginChat() (tea.Model, tea.Cmd) {
	sess, ok := m.selected()
	if !ok {
		m.setFlash("Select a session first", true)
		return m, nil
	}
	return m.openChat(sess.ID)
}

func (m dashModel) closeChat() dashModel {
	m.mode = modeBrowse
	m.chatCompose.Blur()
	if id := m.chat.SessionID; id != "" {
		m.selectedID = id
		// A chat in another project (or none) widens the sidebar to all
		// projects so the board comes back on that session.
		if s, listed := m.chatSession(); listed && (!m.boardOn() || dashOnBoard(s)) {
			if _, visible := m.selected(); !visible && m.filter.Value() == "" {
				m.projectCursor = 0
			}
		}
		m.ensureSelection()
		if m.sidebarSession != m.selectedID {
			m.sidebarSession = ""
		}
	}
	if m.chatFromSidebar {
		m.focus = paneProjects
	}
	return m
}

// startChatFetch reads the open chat, or queues a read behind one in flight.
func (m *dashModel) startChatFetch() tea.Cmd {
	if m.mode != modeChat || m.chat.SessionID == "" {
		return nil
	}
	if m.chatFetching {
		m.chatQueued = true
		return nil
	}
	m.chatFetching = true
	m.chatStale = false
	m.chatLastFetch = m.now()
	backend, ctx, id := m.backend, m.ctx, m.chat.SessionID
	sess, _ := m.chatSession()
	waiting := dashSessionNeedsInput(sess)
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, dashFetchTimeout)
		defer cancel()
		conv, err := backend.Conversation(ctx, id, waiting)
		conv.SessionID = id
		return dashChatMsg{conv: conv, err: err}
	}
}

func (m dashModel) applyChat(msg dashChatMsg) (tea.Model, tea.Cmd) {
	m.chatFetching = false
	var cmd tea.Cmd
	if m.chatQueued {
		m.chatQueued = false
		cmd = m.startChatFetch()
	}
	if msg.conv.SessionID != m.chat.SessionID {
		return m, cmd
	}
	if msg.err != nil {
		if errors.Is(msg.err, errDaemonUnavailable) {
			m.daemonDown = true
		}
		m.chatErr = msg.err
		return m, cmd
	}
	m.chatErr = nil
	if conv := m.keepRead(msg.conv); !reflect.DeepEqual(conv, m.chat) {
		m.chat = conv
	}
	m.chatLoaded = true
	if m.chatPending != "" && !m.chatSending {
		m.chatPending = ""
	}
	return m, cmd
}

// chatPollDue reports whether the open chat should be read again now.
func (m dashModel) chatPollDue() bool {
	return m.mode == modeChat && !m.chatFetching && !m.now().Before(m.chatPollAt())
}

func (m dashModel) chatPollAt() time.Time {
	busy, idle := dashChatPollBusy, dashChatPollIdle
	if m.saving() {
		busy, idle = dashChatPollBusySaving, dashChatPollIdleSaving
		if m.blurred {
			busy, idle = dashChatPollBackground, dashChatPollBackground
		}
	}
	interval := idle
	if m.chat.busy() || m.chatSending || m.chatPending != "" || m.chatStale {
		interval = busy
	}
	return m.chatLastFetch.Add(interval)
}

func (m dashModel) handleChatKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	if msg.String() == "ctrl+x" {
		return m.stopTurn()
	}
	if m.answer.focused {
		switch msg.String() {
		case "pgup", "pgdown", "shift+up", "shift+down", "ctrl+home", "ctrl+end":
		default:
			return m.handleAnswerKey(msg)
		}
	}
	if next, scrolled := m.scrollChatKey(msg.String()); scrolled {
		return next, nil
	}
	switch msg.String() {
	case "tab":
		return m.focusAnswer(true)
	case "esc":
		if m.chatReturn == modeArchive || m.chatReturn == modeInbox {
			m.chatCompose.Blur()
			m.mode = m.chatReturn
			return m, nil
		}
		if m.chatFromOverview && m.chat.SessionID == m.orch.id {
			m.chatCompose.Blur()
			return m.openOverview(m.orch.id)
		}
		return m.closeChat(), nil
	case "enter":
		return m.sendChat()
	case "ctrl+g":
		return m.beginGit(m.chat.SessionID)
	case "ctrl+o":
		id, ok := m.nextOrchestrator()
		if !ok {
			m.setFlash("No other orchestrator is running", false)
			return m, nil
		}
		m.flash = ""
		return m.openChat(id)
	}
	var cmd tea.Cmd
	m.chatCompose, cmd = m.chatCompose.Update(msg)
	return m, cmd
}

func (m dashModel) sendChat() (tea.Model, tea.Cmd) {
	text := strings.TrimSpace(m.chatCompose.Value())
	if text == "" || m.chatSending {
		return m, nil
	}
	if m.daemonDown {
		m.setFlash("The daemon is not reachable", true)
		return m, nil
	}
	m.chatSending = true
	m.chatPending = text
	m.chatSendErr = nil
	m.chatTop = nil
	m.chatCompose.Reset()
	m.flash = ""
	backend, ctx, id := m.backend, m.ctx, m.chat.SessionID
	// A session in a terminal has no chat transcript: type into its terminal
	// the way `ao send` does.
	terminal := m.chat.Mode == sessionModeTUI
	return m, func() tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, commandTimeout)
		defer cancel()
		var err error
		if terminal {
			err = backend.Send(ctx, id, text)
		} else {
			err = backend.SendChat(ctx, id, text)
		}
		return dashChatSentMsg{sessionID: id, text: text, err: err}
	}
}

func (m dashModel) applyChatSent(msg dashChatSentMsg) (tea.Model, tea.Cmd) {
	if msg.sessionID != m.chat.SessionID {
		if msg.err != nil {
			m.setFlash("Message to "+msg.sessionID+" was not sent: "+msg.err.Error(), true)
			if strings.TrimSpace(m.chatDrafts[msg.sessionID]) == "" {
				m.chatDrafts[msg.sessionID] = msg.text
			}
		}
		return m, nil
	}
	m.chatSending = false
	if msg.err != nil {
		m.chatPending = ""
		m.chatSendErr = msg.err
		m.setFlash("Message not sent. Your text is back in the box", true)
		// Give the text back so nothing typed is lost.
		if strings.TrimSpace(m.chatCompose.Value()) == "" {
			m.chatCompose.SetValue(msg.text)
		}
		return m, nil
	}
	if m.chat.Mode == sessionModeTUI {
		m.chatPending = ""
		m.setFlash("Sent to the session's terminal", false)
	}
	cmd := m.startChatFetch()
	return m, cmd
}

// chatSession is the open chat's board row, when the board has it.
func (m dashModel) chatSession() (dashSession, bool) {
	for _, s := range m.snap.Sessions {
		if s.ID == m.chat.SessionID {
			return s, true
		}
	}
	return dashSession{}, false
}

// dashCleanBlock makes untrusted multi-line text safe for the terminal while
// keeping its lines and indentation: escape sequences and control or
// bidi-format characters are removed and tabs become spaces.
func dashCleanBlock(s string) []string {
	s = ansi.Strip(strings.ReplaceAll(s, "\r\n", "\n"))
	raw := strings.Split(s, "\n")
	out := make([]string, 0, len(raw))
	for _, line := range raw {
		var b strings.Builder
		for _, r := range line {
			switch {
			case r == '\t':
				b.WriteString("    ")
			case unicode.IsControl(r), unicode.Is(unicode.Cf, r):
			default:
				b.WriteRune(r)
			}
		}
		out = append(out, strings.TrimRightFunc(b.String(), unicode.IsSpace))
	}
	for len(out) > 0 && out[len(out)-1] == "" {
		out = out[:len(out)-1]
	}
	return out
}

func dashWrapBlock(text string, w int, indent string) []string {
	var out []string
	inner := max(w-ansi.StringWidth(indent), 1)
	for _, line := range dashCleanBlock(text) {
		if line == "" {
			out = append(out, "")
			continue
		}
		for _, wrapped := range strings.Split(ansi.Wrap(line, inner, ""), "\n") {
			out = append(out, indent+wrapped)
		}
	}
	return out
}

func dashActivityLine(e dashChatEntry) (string, lipgloss.Style) {
	label := dashSentence(e.ActivityKind)
	switch e.ActivityKind {
	case "command":
		label = "Ran"
	case "file_change":
		label = "Edited"
	case "mcp_tool":
		label = "Tool"
	case "approval":
		label = "Needs approval"
	case "user_input":
		label = "Question"
	}
	text := label
	summary := dashClean(e.Summary)
	if e.ActivityKind == "user_input" {
		summary = cmp.Or(dashClean(e.Detail.Message), summary)
	}
	if summary != "" {
		text += ": " + summary
	}
	style := dashMuted
	switch e.Status {
	case "failed":
		text += " (failed)"
		style = lipgloss.NewStyle().Foreground(dashColorFailure)
	case "cancelled":
		text += " (cancelled)"
	case "pending":
		style = lipgloss.NewStyle().Foreground(dashColorNeedsYou)
	case "running":
		text += " …"
		style = lipgloss.NewStyle().Foreground(dashColorWorking)
	}
	return text, style
}

// dashTranscript is the last wrapped transcript. Wrapping is most of the work
// of drawing a chat, and typing does not change it.
type dashTranscript struct {
	key   dashTranscriptKey
	lines []string
	// starts is the first line of each entry.
	starts []int
}

type dashTranscriptKey struct {
	first      *dashChatEntry
	live       *string
	count, w   int
	more, dark bool
	agent      string
	theme      string
}

// renderChatTranscript renders the whole transcript as lines of width w.
func (m dashModel) renderChatTranscript(w int) []string {
	lines := m.wrappedTranscript(w)
	if m.chatPending == "" {
		return lines
	}
	lines = append(slices.Clip(lines), lipgloss.NewStyle().Bold(true).Foreground(dashColorWorking).Render("You")+dashMuted.Render(" (sending…)"))
	return append(lines, dashWrapBlock(m.chatPending, w, "  ")...)
}

func (m dashModel) wrappedTranscript(w int) []string {
	agent := cmp.Or(m.chat.Harness, "Agent")
	if s, ok := m.chatSession(); ok && s.Harness != "" {
		agent = s.Harness
	}
	entries := m.chatEntries()
	key := dashTranscriptKey{count: len(entries), w: w, more: m.chat.HasMoreBefore, dark: m.dark(), agent: agent, theme: m.prefs.Theme}
	if len(m.term.lines) > 0 {
		key.live = &m.term.lines[0]
	}
	if key.count > 0 && len(m.chat.Entries) > 0 {
		key.first = &m.chat.Entries[0]
	}
	if m.transcript.key == key && key.count > 0 {
		return m.transcript.lines
	}
	var lines []string
	if m.chat.HasMoreBefore {
		lines = append(lines, dashMuted.Render("Earlier messages are not shown."), "")
	}
	starts := make([]int, 0, len(entries))
	for i, e := range entries {
		if i > 0 && e.Kind != "activity" && entries[i-1].Kind == "activity" {
			lines = append(lines, "")
		}
		starts = append(starts, len(lines))
		switch e.Kind {
		case "message":
			if e.Continuation {
				lines = append(lines, dashMuted.Render("Continue"), "")
				continue
			}
			label := dashBold.Render(dashClean(agent))
			if e.Role == "user" {
				who := "You"
				if e.Origin != "human" {
					who = cmp.Or(dashClean(e.SenderDisplayName), "Orchestrator")
				}
				label = lipgloss.NewStyle().Bold(true).Foreground(dashColorWorking).Render(who)
			}
			if e.Streaming {
				label += dashMuted.Render(" …")
			}
			lines = append(lines, label)
			lines = append(lines, dashWrapBlock(e.Text, w, "  ")...)
			lines = append(lines, "")
		case "activity":
			text, style := dashActivityLine(e)
			lines = append(lines, style.Render(fitText("  "+text, w)))
		case dashEntryLive:
			lines = append(lines, dashBold.Render(dashClean(agent))+dashMuted.Render(" …"))
			for _, line := range m.term.lines {
				lines = append(lines, strings.TrimRight("  "+ansi.Truncate(line, max(w-2, 1), "…"), " "))
			}
			lines = append(lines, "")
		case dashEntryError:
			lines = append(lines, dashErrorBlock("The agent stopped: "+e.Text, w)...)
			lines = append(lines, "")
		}
	}
	*m.transcript = dashTranscript{key: key, lines: lines, starts: starts}
	return lines
}

func dashErrorBlock(text string, w int) []string {
	lines := dashWrapBlock(text, w, "  ")
	for i, line := range lines {
		lines[i] = lipgloss.NewStyle().Foreground(dashColorFailure).Render(line)
	}
	return lines
}

// renderChatBody renders everything above the composer as lines of width w.
func (m dashModel) renderChatBody(w int) []string {
	var body []string
	switch {
	case m.chatErr != nil:
		body = append(body, lipgloss.NewStyle().Foreground(dashColorFailure).Render(fitText("Could not read the chat: "+dashClean(m.chatErr.Error()), w)))
	case !m.chatLoaded:
		body = append(body, dashMuted.Render("Loading chat…"))
	case m.chat.Mode == sessionModeTUI:
		body = append(body,
			dashMuted.Render(fitText("This session runs in a terminal. These are its recent turns.", w)),
			dashMuted.Render(fitText("Messages you send are typed into it.", w)),
			"")
		body = append(body, m.renderChatTranscript(w)...)
	default:
		body = m.renderChatTranscript(w)
		if len(body) == 0 {
			body = append(body, dashMuted.Render("No messages yet. Write the first one below."))
		}
	}
	if s, ok := m.chatSession(); ok && s.ProvisionState == "failed" {
		body = append(slices.Clip(body), "")
		body = append(body, dashErrorBlock("The agent could not start: "+s.ProvisionError, w)...)
		body = append(body, dashErrorBlock("Fix the cause, then run: ao session resume-agent "+s.ID, w)...)
	}
	if m.chatSendErr != nil {
		body = append(slices.Clip(body), "")
		body = append(body, dashErrorBlock("Not sent: "+m.chatSendErr.Error(), w)...)
	}
	return body
}

func (m dashModel) renderChat(w int) []string {
	title := m.chat.SessionID
	if s, ok := m.chatSession(); ok {
		title = dashSessionTitle(s)
		if s.Kind == "orchestrator" {
			title = m.chatTargetLabel(s.ProjectID) + " orchestrator"
		}
	}
	state := ""
	archived := slices.IndexFunc(m.archive.sessions, func(s dashSession) bool { return s.ID == m.chat.SessionID })
	switch {
	case m.chatReturn == modeArchive && archived >= 0:
		title, state = dashSessionTitle(m.archive.sessions[archived]), "Archived"
	case m.chat.Mode == sessionModeTUI:
		state = "Terminal"
		if s, ok := m.chatSession(); ok && m.liveHandle() != "" {
			state = dashActivityLabel(s.Activity.State)
		}
	case m.chat.Controller != "":
		state = dashSentence(m.chat.Controller)
	}
	head := dashBold.Render(dashClean(title))
	if state != "" {
		head += dashMuted.Render("   " + state)
	}
	lines := make([]string, 0, m.mainHeight())
	lines = append(lines, fitLine(head, w), "")
	body := m.renderChatBody(w)

	viewH := m.chatViewHeight()
	start := m.chatStart(body)
	visible := slices.Clone(body[start:min(start+viewH, len(body))])
	for len(visible) < viewH {
		visible = append(visible, "")
	}
	lines = append(lines, visible...)
	lines = append(lines, dashRule.Render(strings.Repeat("─", max(w, 1))))
	bar := ""
	for _, part := range m.chatBar(body, w) {
		bar += part.style.Render(part.text)
	}
	lines = append(lines, fitLine(bar, w))
	lines = append(lines, m.answerLines(w)...)
	lines = append(lines, strings.Split(m.chatCompose.View(), "\n")...)
	return lines
}
