package cli

import (
	"context"
	"io"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	vt "github.com/unixshells/vt-go"
)

const (
	// dashEntryLive is the row dash adds for a terminal session's open turn.
	dashEntryLive = "live"
	// dashLiveRows is the terminal height asked for: what scrolls off between
	// two reads is lost, so it is taller than most windows.
	dashLiveRows = 50
	dashLiveMax  = 2000
	// dashLiveSettle skips a screen that is still being repainted.
	dashLiveSettle = 30 * time.Millisecond
	dashLiveWait   = 300 * time.Millisecond
)

// dashScreen is the current screen of a terminal session.
type dashScreen struct {
	mu      sync.Mutex
	term    *vt.SafeEmulator
	changed bool
	last    time.Time
	// inOSC and escaped are where dropOSC stopped in the previous write.
	inOSC, escaped bool
}

func newDashScreen(cols, rows int) *dashScreen {
	s := &dashScreen{}
	s.reset(cols, rows)
	return s
}

func (s *dashScreen) reset(cols, rows int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closeTerm()
	s.term, s.inOSC, s.escaped = vt.NewSafeEmulator(cols, rows), false, false
	// Its answers to terminal queries have to be read, or Write blocks.
	go func(r io.Reader) { _, _ = io.Copy(io.Discard, r) }(s.term)
}

func (s *dashScreen) closeTerm() {
	if s.term == nil {
		return
	}
	// Ends the reader; the emulator's own Close races with it.
	if pipe, ok := s.term.InputPipe().(io.Closer); ok {
		_ = pipe.Close()
	}
}

func (s *dashScreen) write(p []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, _ = s.term.Write(s.dropOSC(p))
	s.changed, s.last = true, time.Now()
}

// dropOSC removes window titles and links. The emulator ends one at byte 0x9C,
// which is also part of "✳", and would print the rest of the title.
func (s *dashScreen) dropOSC(p []byte) []byte {
	const esc, bel = 0x1b, 0x07
	out := make([]byte, 0, len(p)+1)
	for _, c := range p {
		switch {
		case s.inOSC:
			s.inOSC = c != bel && (!s.escaped || c != '\\')
			s.escaped = c == esc
			if !s.inOSC {
				s.escaped = false
			}
		case s.escaped && c == ']':
			s.inOSC, s.escaped = true, false
		default:
			if s.escaped {
				out = append(out, esc)
			}
			s.escaped = c == esc
			if !s.escaped {
				out = append(out, c)
			}
		}
	}
	return out
}

func (s *dashScreen) resize(cols, rows int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if cols > 0 && rows > 0 {
		s.term.Resize(cols, rows)
	}
}

func (s *dashScreen) dirty() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.changed
}

// read waits briefly for a repaint to finish and returns the screen's lines.
func (s *dashScreen) read() []string {
	for deadline := time.Now().Add(dashLiveWait); ; time.Sleep(dashLiveSettle / 3) {
		s.mu.Lock()
		if time.Since(s.last) >= dashLiveSettle || time.Now().After(deadline) {
			s.changed = false
			text := s.term.String()
			s.mu.Unlock()
			return strings.Split(text, "\n")
		}
		s.mu.Unlock()
	}
}

type dashMuxMessage struct {
	Ch     string `json:"ch"`
	ID     string `json:"id,omitempty"`
	Type   string `json:"type"`
	Data   []byte `json:"data,omitempty"`
	Cols   int    `json:"cols,omitempty"`
	Rows   int    `json:"rows,omitempty"`
	Role   string `json:"role,omitempty"`
	Attach int    `json:"attach,omitempty"`
}

// FollowTerminal shows a session's terminal on screen until ctx ends, over the
// socket the desktop app's terminal uses. As a secondary viewer it takes the
// desktop's size when that has the terminal open, and it never types.
func (b httpDashBackend) FollowTerminal(ctx context.Context, handle string, cols, rows int, screen *dashScreen) {
	for ctx.Err() == nil {
		if b.followTerminalOnce(ctx, handle, cols, rows, screen) {
			return
		}
		select {
		case <-ctx.Done():
		case <-time.After(2 * time.Second):
		}
	}
}

// followTerminalOnce reports whether the terminal itself ended.
func (b httpDashBackend) followTerminalOnce(ctx context.Context, handle string, cols, rows int, screen *dashScreen) bool {
	base, err := b.c.daemonBaseURL(ctx)
	if err != nil {
		return false
	}
	conn, resp, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(base, "http")+"/mux", nil)
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		return false
	}
	defer func() { _ = conn.CloseNow() }()
	conn.SetReadLimit(-1)
	screen.reset(cols, rows)
	open := dashMuxMessage{Ch: "terminal", Type: "open", ID: handle, Role: "secondary", Cols: cols, Rows: rows, Attach: 1}
	if err := wsjson.Write(ctx, conn, open); err != nil {
		return false
	}
	for {
		var msg dashMuxMessage
		if err := wsjson.Read(ctx, conn, &msg); err != nil {
			return false
		}
		if msg.Ch != "terminal" || msg.ID != handle {
			continue
		}
		switch msg.Type {
		case "data":
			screen.write(msg.Data)
		case "resize":
			screen.resize(msg.Cols, msg.Rows)
		case "exited":
			return true
		}
	}
}

// dashLive is the open turn of the terminal session in the chat view.
type dashLive struct {
	sessionID string
	screen    *dashScreen
	stop      context.CancelFunc
	cols      int
	reading   bool
	lastRead  time.Time
	lines     []string
}

type dashLiveMsg struct {
	screen *dashScreen
	lines  []string
}

// chatEntries are the transcript's rows, the open turn's live one last.
func (m dashModel) chatEntries() []dashChatEntry {
	if len(m.term.lines) == 0 || m.term.sessionID != m.chat.SessionID {
		return m.chat.Entries
	}
	return append(slices.Clip(m.chat.Entries), dashChatEntry{Kind: dashEntryLive, ID: "live-" + m.term.sessionID})
}

// liveHandle is the terminal to follow: the open chat's while its agent has a
// turn open.
func (m dashModel) liveHandle() string {
	if m.mode != modeChat || !m.chatLoaded || m.chat.Mode != sessionModeTUI {
		return ""
	}
	s, ok := m.chatSession()
	if !ok || !slices.Contains([]string{"active", "waiting_input", "blocked"}, s.Activity.State) {
		return ""
	}
	return s.TerminalHandleID
}

func (m *dashModel) stopLive() {
	if m.term.stop != nil {
		m.term.stop()
		m.term.stop, m.term.screen, m.term.reading = nil, nil, false
	}
}

// syncLive starts, reads or ends the follower as the open chat needs.
func (m *dashModel) syncLive() tea.Cmd {
	handle, cols := m.liveHandle(), max(m.mainWidth()-2, 20)
	if handle == "" || m.term.sessionID != m.chat.SessionID || m.term.cols != cols {
		m.stopLive()
	}
	if m.term.sessionID != m.chat.SessionID {
		m.term = dashLive{sessionID: m.chat.SessionID}
	}
	if handle == "" {
		// The saved reply replaces the live text, unless that is being read.
		if n := len(m.chat.Entries); m.chatTop == nil && n > 0 && m.chat.Entries[n-1].Role == "assistant" {
			m.frame.valid = m.frame.valid && len(m.term.lines) == 0
			m.term.lines = nil
		}
		return nil
	}
	if m.term.stop == nil {
		ctx, stop := context.WithCancel(m.ctx)
		screen := newDashScreen(cols, dashLiveRows)
		m.term.screen, m.term.stop, m.term.cols, m.term.lastRead = screen, stop, cols, time.Time{}
		go func() {
			m.backend.FollowTerminal(ctx, handle, cols, dashLiveRows, screen)
			<-ctx.Done()
			screen.mu.Lock()
			defer screen.mu.Unlock()
			screen.closeTerm()
		}()
	}
	if m.term.reading || !m.term.screen.dirty() || m.now().Sub(m.term.lastRead) < dashTickEvery/2 {
		return nil
	}
	m.term.reading, m.term.lastRead = true, m.now()
	screen := m.term.screen
	return func() tea.Msg { return dashLiveMsg{screen: screen, lines: screen.read()} }
}

func (m dashModel) applyLive(msg dashLiveMsg) dashModel {
	if msg.screen != m.term.screen {
		return m
	}
	m.term.reading = false
	next := m.mergeLive(msg.lines)
	if slices.Equal(next, m.term.lines) {
		return m
	}
	m.term.lines = next
	m.frame.valid = false
	return m
}

func (m dashModel) mergeLive(screen []string) []string {
	request := ""
	if n := len(m.chat.Entries); n > 0 && m.chat.Entries[n-1].Role == "user" {
		request = m.chat.Entries[n-1].Text
	}
	lines, whole := dashTurnLines(screen, request)
	wrapped := make([]string, 0, len(lines))
	for _, line := range lines {
		wrapped = append(wrapped, strings.Split(ansi.Wrap(line, m.term.cols, ""), "\n")...)
	}
	return dashMergeLive(m.term.lines, wrapped, m.liveHeld(), whole)
}

// liveHeld is how many live lines are on or above a scrolled-up screen; those
// must not change under the reader.
func (m dashModel) liveHeld() int {
	entries := m.chatEntries()
	if m.chatTop == nil || len(entries) == len(m.chat.Entries) {
		return 0
	}
	body := m.renderChatBody(m.mainWidth())
	at := m.chatTranscriptAt() + m.transcript.starts[len(entries)-1] + 1
	return clampInt(m.chatStart(body)+m.chatViewHeight()-at, 0, len(m.term.lines))
}

var (
	// dashSpinnerLine is an agent's own status row, such as "✻ Thinking… (12s)".
	dashSpinnerLine = regexp.MustCompile(`^[^\w\s⏺●•│┃└⎿❯›>$#*-]\s+\S.*…`)
	// dashKeyHintLine is a hint about keys that work only in the terminal.
	dashKeyHintLine = regexp.MustCompile(`^\s*\((ctrl|esc|shift|tab)\b[^)]*\)$|\besc to cancel\b`)
	dashChoiceLine  = regexp.MustCompile(`^\s*❯\s+\d+\.\s`)
	dashDotTimer    = regexp.MustCompile(` · (\d+[smh])`)
)

// dashTurnLines keeps the part of an agent's screen that belongs to the open
// turn: below its request, when that is still on screen, and above the message
// box. whole reports whether the request was found.
func dashTurnLines(screen []string, request string) (lines []string, whole bool) {
	lines = make([]string, len(screen))
	for i, line := range screen {
		lines[i] = strings.TrimRight(strings.Map(func(r rune) rune {
			switch {
			case unicode.IsSpace(r):
				return ' '
			case unicode.IsControl(r) || unicode.Is(unicode.Cf, r):
				return -1
			}
			return r
		}, line), " ")
	}
	rule := func(line string) bool {
		n := strings.Count(line, "─")
		return n >= 10 && n*2 >= ansi.StringWidth(line)
	}
	// A question has numbered choices where the message box would be.
	asking := slices.ContainsFunc(lines[max(len(lines)-30, 0):], dashChoiceLine.MatchString)
	if asking {
		lines = slices.DeleteFunc(lines, rule)
	}
	for i := len(lines) - 1; i >= 0; i-- {
		if !rule(lines[i]) {
			continue
		}
		for j := i - 1; j >= max(i-12, 0); j-- {
			if rule(lines[j]) {
				i = j
			}
		}
		lines = lines[:i]
		break
	}
	for i := len(lines) - 1; i >= max(len(lines)-8, 0); i-- {
		if dashSpinnerLine.MatchString(lines[i]) {
			lines = lines[:i]
			break
		}
	}
	squash := func(s string) string { return strings.Join(strings.Fields(s), "") }
	request = squash(request)
	for i := len(lines) - 1; i >= 0 && request != ""; i-- {
		text := squash(strings.TrimLeft(lines[i], "❯›>│ "))
		if len(text) >= min(len(request), 12) && strings.Contains(request, text) {
			lines, whole = lines[i+1:], true
			for len(lines) > 0 && lines[0] != "" && strings.Contains(request, squash(lines[0])) {
				lines = lines[1:]
			}
			break
		}
	}
	kept := make([]string, 0, len(lines))
	for _, line := range lines {
		if dashKeyHintLine.MatchString(line) || line == "" && (len(kept) == 0 || kept[len(kept)-1] == "") {
			continue
		}
		kept = append(kept, dashDotTimer.ReplaceAllString(line, "  $1"))
	}
	if n := len(kept); n > 0 && kept[n-1] == "" {
		kept = kept[:n-1]
	}
	return kept, whole
}

// dashMergeLive joins a newer screen onto the lines already collected, so what
// scrolled off the agent's screen stays readable. The first held lines never
// change.
func dashMergeLive(old, screen []string, held int, whole bool) []string {
	if len(screen) == 0 && !whole {
		return old
	}
	at := -1
	const window = 3
	for skip := 0; at < 0 && skip+window <= len(screen); skip++ {
		probe := screen[skip : skip+window]
		if strings.Join(probe, "") == "" {
			continue
		}
		for i := len(old) - window; i >= skip; i-- {
			if slices.Equal(old[i:i+window], probe) {
				at = i - skip
				break
			}
		}
	}
	switch {
	case at >= 0:
	case whole || len(old) <= window:
		at = 0
	default:
		at = len(old)
	}
	if at < held {
		screen = screen[min(held-at, len(screen)):]
		at = held
	}
	out := append(slices.Clone(old[:at]), screen...)
	if held == 0 && len(out) > dashLiveMax {
		out = out[len(out)-dashLiveMax:]
	}
	return out
}
