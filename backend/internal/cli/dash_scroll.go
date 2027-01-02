package cli

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

const (
	dashWheelLines = 3
	// dashChatHead is the lines above the transcript: the title and a blank.
	dashChatHead = 2
	// dashChatBarLines is a rule and the scroll buttons.
	dashChatBarLines = 2
)

// dashChatAnchor holds a scrolled transcript in place by the entry at its top,
// so replies arriving below cannot move what is being read.
type dashChatAnchor struct {
	entry  dashChatEntry
	index  int
	offset int
}

func (a dashChatAnchor) is(e dashChatEntry) bool {
	if a.entry.ID != "" || e.ID != "" {
		return a.entry.ID == e.ID
	}
	return a.entry.Kind == e.Kind && a.entry.Role == e.Role && a.entry.Sequence == e.Sequence && a.entry.Text == e.Text
}

// find is the anchored entry's index now, the nearest when several match.
func (a dashChatAnchor) find(entries []dashChatEntry) (int, bool) {
	best, found := 0, false
	for i, e := range entries {
		if a.is(e) && (!found || absInt(i-a.index) < absInt(best-a.index)) {
			best, found = i, true
		}
	}
	return best, found
}

func absInt(n int) int { return max(n, -n) }

// chatViewHeight is the number of transcript lines the chat view shows.
func (m dashModel) chatViewHeight() int {
	return max(m.mainHeight()-dashChatHead-dashChatBarLines-dashChatComposeHeight-len(m.answerLines(m.mainWidth())), 1)
}

// chatTranscriptAt is where the transcript starts in the chat's body.
func (m dashModel) chatTranscriptAt() int {
	if m.chat.Mode == sessionModeTUI {
		return dashTerminalNoteLines
	}
	return 0
}

// chatStart is the first body line on screen.
func (m dashModel) chatStart(body []string) int {
	end := max(len(body)-m.chatViewHeight(), 0)
	if m.chatTop == nil {
		return end
	}
	at, ok := m.chatTop.find(m.chatEntries())
	if !ok || at >= len(m.transcript.starts) {
		return 0
	}
	return clampInt(m.chatTranscriptAt()+m.transcript.starts[at]+m.chatTop.offset, 0, end)
}

// scrollChat moves the transcript by lines, down when positive.
func (m dashModel) scrollChat(lines int) dashModel {
	body := m.renderChatBody(m.mainWidth())
	end := max(len(body)-m.chatViewHeight(), 0)
	start := clampInt(m.chatStart(body)+lines, 0, end)
	entries := m.chatEntries()
	if start == end || len(entries) == 0 {
		m.chatTop = nil
		return m
	}
	if m.chatTop == nil {
		m.chatSeen = entries[len(entries)-1].Sequence
	}
	line, at := start-m.chatTranscriptAt(), 0
	for i, first := range m.transcript.starts {
		if first <= line {
			at = i
		}
	}
	m.chatTop = &dashChatAnchor{entry: entries[at], index: at, offset: line - m.transcript.starts[at]}
	return m
}

const dashScrollAll = 1 << 20

func (m dashModel) scrollChatKey(keyName string) (dashModel, bool) {
	half := max(m.chatViewHeight()/2, 1)
	empty := m.chatCompose.Value() == ""
	switch keyName {
	case "pgup", "ctrl+b":
		return m.scrollChat(-half), true
	case "pgdown", "ctrl+f":
		return m.scrollChat(half), true
	case "shift+up":
		return m.scrollChat(-1), true
	case "shift+down":
		return m.scrollChat(1), true
	case "ctrl+home":
		return m.scrollChat(-dashScrollAll), true
	case "ctrl+end":
		return m.scrollChat(dashScrollAll), true
	}
	// With nothing typed these keys have no use in the message box.
	if empty {
		switch keyName {
		case "up":
			return m.scrollChat(-1), true
		case "down":
			return m.scrollChat(1), true
		case "home":
			return m.scrollChat(-dashScrollAll), true
		case "end":
			return m.scrollChat(dashScrollAll), true
		}
	}
	return m, false
}

func (m dashModel) handleWheel(msg tea.MouseWheelMsg) dashModel {
	var lines int
	switch msg.Button {
	case tea.MouseWheelUp:
		lines = -dashWheelLines
	case tea.MouseWheelDown:
		lines = dashWheelLines
	default:
		return m
	}
	switch m.mode {
	case modeChat:
		return m.scrollChat(lines)
	case modeOrchestrator:
		m.orch.scroll = clampInt(m.orch.scroll+lines, 0, m.overviewMaxScroll())
	}
	return m
}

// dashBarPart is a piece of the bar under the transcript; one with lines is a
// button that scrolls by that much.
type dashBarPart struct {
	text  string
	style lipgloss.Style
	lines int
}

func (m dashModel) chatBar(body []string, w int) []dashBarPart {
	start, viewH := m.chatStart(body), m.chatViewHeight()
	above, below := start, max(len(body)-start-viewH, 0)
	if above == 0 && below == 0 {
		return nil
	}
	half := max(viewH/2, 1)
	button := func(text string, lines, room int) dashBarPart {
		style := dashPlain
		if room == 0 {
			style = dashMuted
		}
		return dashBarPart{text: text, style: style, lines: lines}
	}
	gap := dashBarPart{text: "   ", style: dashPlain}
	note := dashBarPart{text: "  ", style: lipgloss.NewStyle().Foreground(dashColorWorking), lines: dashScrollAll}
	if n := m.chatUnseen(); n > 0 && below > 0 {
		note.text += fmt.Sprintf("%d new message%s", n, pluralS(n))
	}
	buttons := []dashBarPart{
		button("Top", -dashScrollAll, above), gap, button("Up", -half, above), gap,
		button("Down", half, below), gap, button("Bottom", dashScrollAll, below),
	}
	used := ansi.StringWidth(note.text)
	for _, b := range buttons {
		used += ansi.StringWidth(b.text)
	}
	return append([]dashBarPart{note, {text: strings.Repeat(" ", max(w-used, 2)), style: dashPlain}}, buttons...)
}

// chatUnseen counts the messages that arrived while scrolled up.
func (m dashModel) chatUnseen() int {
	if m.chatTop == nil {
		return 0
	}
	n := 0
	for _, e := range m.chat.Entries {
		if e.Kind == "message" && e.Sequence > m.chatSeen {
			n++
		}
	}
	return n
}

func (m dashModel) handleClick(msg tea.MouseClickMsg) dashModel {
	if m.mode != modeChat || msg.Button != tea.MouseLeft {
		return m
	}
	// The header and its rule are above the body.
	barY := 2 + len(m.renderNotice()) + dashChatHead + m.chatViewHeight() + dashChatBarLines - 1
	x := msg.X
	if sw := m.sidebarWidth(); sw > 0 {
		x -= sw + 3
	}
	if msg.Y != barY || x < 0 {
		return m
	}
	w := m.mainWidth()
	for _, part := range m.chatBar(m.renderChatBody(w), w) {
		if x -= ansi.StringWidth(part.text); x < 0 {
			if part.lines == 0 {
				return m
			}
			return m.scrollChat(part.lines)
		}
	}
	return m
}

// keepRead keeps the messages a newer read no longer includes while the
// transcript is scrolled up: a read covers only the newest ones.
func (m dashModel) keepRead(conv dashConversation) dashConversation {
	if m.chatTop == nil || conv.SessionID != m.chat.SessionID || len(conv.Entries) == 0 {
		return conv
	}
	at, ok := dashChatAnchor{entry: conv.Entries[0]}.find(m.chat.Entries)
	if !ok || at == 0 {
		return conv
	}
	conv.Entries = append(m.chat.Entries[:at:at], conv.Entries...)
	conv.HasMoreBefore = m.chat.HasMoreBefore
	return conv
}
