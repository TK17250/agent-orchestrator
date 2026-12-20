package cli

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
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
	// dashChatPollBusy refreshes a chat while the agent is answering, so
	// streamed text shows up without waiting for a change event.
	dashChatPollBusy = time.Second
	// dashChatPollIdle is the chat's safety-net refresh.
	dashChatPollIdle      = 5 * time.Second
	dashChatComposeHeight = 3
)

// dashChatEntry is one transcript row: a message or an agent activity.
type dashChatEntry struct {
	Kind              string `json:"kind"`
	ID                string `json:"id"`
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
func (b httpDashBackend) Conversation(ctx context.Context, sessionID string) (dashConversation, error) {
	conv := dashConversation{SessionID: sessionID}
	var snap struct {
		Mode          string            `json:"mode"`
		Harness       string            `json:"harness"`
		Controller    string            `json:"controller"`
		HasMoreBefore bool              `json:"hasMoreBefore"`
		Messages      []json.RawMessage `json:"messages"`
		Activities    []json.RawMessage `json:"activities"`
	}
	params := url.Values{"limit": {strconv.Itoa(dashChatLimit)}}
	err := b.c.getJSON(ctx, apiPath("sessions/"+url.PathEscape(sessionID)+"/conversation", params), &snap)
	var apiErr apiResponseError
	if errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusConflict && apiErr.ErrorBody.Code == "SESSION_MODE_MISMATCH" {
		conv.Mode = sessionModeTUI
		return conv, nil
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
		if json.Unmarshal(raw, &e) == nil && e.Kind != "" {
			conv.Entries = append(conv.Entries, e)
		}
	}
	sort.SliceStable(conv.Entries, func(i, j int) bool { return conv.Entries[i].Sequence < conv.Entries[j].Sequence })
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
	return b.c.retryWhileCode(ctx, []string{"CHAT_INTERFACE_TRANSITION"}, func() error {
		return b.c.postJSON(ctx, path, body, nil)
	})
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
	m.mode = modeChat
	if m.chat.SessionID != sessionID {
		m.chat = dashConversation{SessionID: sessionID}
		m.chatLoaded = false
		m.chatErr = nil
		m.chatPending = ""
		m.chatCompose.Reset()
	}
	m.chatScroll = 0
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
		if _, onBoard := m.chatSession(); onBoard {
			if _, visible := m.selected(); !visible && m.filter.Value() == "" {
				m.projectCursor = 0
			}
		}
		m.ensureSelection()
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
	m.chatLastFetch = m.now()
	backend, ctx, id := m.backend, m.ctx, m.chat.SessionID
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, dashFetchTimeout)
		defer cancel()
		conv, err := backend.Conversation(ctx, id)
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
	m.chat = msg.conv
	m.chatLoaded = true
	if m.chatPending != "" && !m.chatSending {
		m.chatPending = ""
	}
	return m, cmd
}

// chatPollDue reports whether the open chat should be read again now.
func (m dashModel) chatPollDue() bool {
	if m.mode != modeChat || m.chatFetching {
		return false
	}
	interval := dashChatPollIdle
	if m.chat.busy() || m.chatSending || m.chatPending != "" {
		interval = dashChatPollBusy
	}
	return m.now().Sub(m.chatLastFetch) >= interval
}

func (m dashModel) handleChatKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		return m.closeChat(), nil
	case "pgup", "ctrl+b":
		m.chatScroll = min(m.chatScroll+max(m.chatViewHeight()/2, 1), m.chatMaxScroll())
		return m, nil
	case "pgdown", "ctrl+f":
		m.chatScroll = max(m.chatScroll-max(m.chatViewHeight()/2, 1), 0)
		return m, nil
	case "enter":
		return m.sendChat()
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
	m.chatScroll = 0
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
	m.chatSending = false
	if msg.err != nil {
		m.chatPending = ""
		m.setFlash(msg.err.Error(), true)
		// Give the text back so nothing typed is lost.
		if msg.sessionID == m.chat.SessionID && strings.TrimSpace(m.chatCompose.Value()) == "" {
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

// chatViewHeight is the number of transcript lines the chat view shows.
func (m dashModel) chatViewHeight() int {
	return max(m.bodyHeight()-dashChatComposeHeight-4, 1)
}

// chatMaxScroll is how far the transcript can scroll up before its start
// reaches the top of the view.
func (m dashModel) chatMaxScroll() int {
	if m.chat.Mode == sessionModeTUI {
		return 0
	}
	return max(len(m.renderChatTranscript(m.mainWidth()))-m.chatViewHeight(), 0)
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
	if summary := dashClean(e.Summary); summary != "" {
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

// renderChatTranscript renders the whole transcript as lines of width w.
func (m dashModel) renderChatTranscript(w int) []string {
	agent := cmp.Or(m.chat.Harness, "Agent")
	if s, ok := m.chatSession(); ok && s.Harness != "" {
		agent = s.Harness
	}
	var lines []string
	if m.chat.HasMoreBefore {
		lines = append(lines, dashMuted.Render("Earlier messages are not shown."), "")
	}
	for _, e := range m.chat.Entries {
		switch e.Kind {
		case "message":
			if e.Continuation {
				lines = append(lines, dashMuted.Render("· Continue"), "")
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
			lines = append(lines, style.Render(fitText("  · "+text, w)))
		}
	}
	if m.chatPending != "" {
		lines = append(lines, lipgloss.NewStyle().Bold(true).Foreground(dashColorWorking).Render("You")+dashMuted.Render(" (sending…)"))
		lines = append(lines, dashWrapBlock(m.chatPending, w, "  ")...)
	}
	return lines
}

func (m dashModel) renderChat(w, h int) []string {
	title := m.chat.SessionID
	if s, ok := m.chatSession(); ok {
		title = dashSessionTitle(s)
	}
	state := ""
	switch {
	case m.chat.Mode == sessionModeTUI:
		state = "Terminal session"
	case m.chat.Controller != "":
		state = dashSentence(m.chat.Controller)
	}
	head := dashBold.Render("Chat · ") + dashBold.Render(dashClean(title))
	if state != "" {
		head += dashMuted.Render(" · " + state)
	}
	lines := []string{fitLine(head, w), ""}

	var body []string
	switch {
	case m.chatErr != nil:
		body = append(body, lipgloss.NewStyle().Foreground(dashColorFailure).Render(fitText("Could not read the chat: "+dashClean(m.chatErr.Error()), w)))
	case !m.chatLoaded:
		body = append(body, dashMuted.Render("Loading chat…"))
	case m.chat.Mode == sessionModeTUI:
		body = append(body,
			dashMuted.Render(fitText("This session runs in a terminal, so Orchestrator keeps no chat transcript for it.", w)),
			dashMuted.Render(fitText("Messages you send here are typed into its terminal, like `ao send`.", w)))
		if m.chatPending != "" {
			body = append(body, "", dashMuted.Render("Sending…"))
		}
	default:
		body = m.renderChatTranscript(w)
		if len(body) == 0 {
			body = append(body, dashMuted.Render("No messages yet. Write the first one below."))
		}
	}

	viewH := max(h-len(lines)-dashChatComposeHeight-2, 1)
	scroll := clampInt(m.chatScroll, 0, max(len(body)-viewH, 0))
	end := len(body) - scroll
	start := max(end-viewH, 0)
	visible := body[start:end]
	if start > 0 {
		visible = append([]string{dashMuted.Render(fitText("↑ more (pgup)", w))}, visible[min(1, len(visible)):]...)
	}
	for len(visible) < viewH {
		visible = append(visible, "")
	}
	lines = append(lines, visible...)
	rule := "─"
	if scroll > 0 {
		lines = append(lines, dashMuted.Render(fitText(strings.Repeat(rule, 2)+" ↓ newer messages (pgdn) ", w)))
	} else {
		lines = append(lines, dashMuted.Render(strings.Repeat(rule, max(w, 1))))
	}
	lines = append(lines, strings.Split(m.chatCompose.View(), "\n")...)
	return lines
}
