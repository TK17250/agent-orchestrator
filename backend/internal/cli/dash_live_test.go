package cli

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
)

func TestDashTurnLinesKeepsOnlyTheOpenTurn(t *testing.T) {
	rule := strings.Repeat("─", 40)
	screen := []string{
		"⏺ An earlier answer", "", "❯ Fix the login redirect and then run all", "  of the tests", "",
		"⏺ Reading the handler.", "", "⏺ Running 1 shell command · 5s…", "  ⎿  $ go test ./...", "     (ctrl+b to run in background)", "", "", "",
		"✻ Thinking… (31s · ↓ 383 tokens)", "  ⎿  Tip: press a key", "", rule, "❯ ", rule, "  status",
	}
	got, whole := dashTurnLines(screen, "Fix the login redirect and then run all of the tests")
	want := []string{"⏺ Reading the handler.", "", "⏺ Running 1 shell command  5s…", "  ⎿  $ go test ./..."}
	if !whole || !slices.Equal(got, want) {
		t.Fatalf("turn lines = %q, whole %v", got, whole)
	}

	screen = []string{"❯ Pick a colour", "", "⏺ Here is the question.", "", rule, "  Red or blue?", "  ❯ 1. Red", "    2. Blue", "", "  enter to select, esc to cancel"}
	got, _ = dashTurnLines(screen, "Pick a colour")
	want = []string{"⏺ Here is the question.", "", "  Red or blue?", "  ❯ 1. Red", "    2. Blue"}
	if !slices.Equal(got, want) {
		t.Fatalf("question lines = %q", got)
	}
}

func TestDashScreenDropsWindowTitles(t *testing.T) {
	screen := newDashScreen(40, 2)
	for _, part := range []string{"one\x1b", "]0;\xe2\x9c", "\xb3 Claude Code\a two\x1b", "[1m three", "\x1b]8;;http://x\x1b\\ four"} {
		screen.write([]byte(part))
	}
	if got := strings.TrimSpace(screen.read()[0]); got != "one two three four" {
		t.Fatalf("screen = %q", got)
	}
}

func TestDashMergeLiveKeepsWhatScrolledOff(t *testing.T) {
	line := func(from, to int) []string {
		var out []string
		for i := from; i <= to; i++ {
			out = append(out, fmt.Sprintf("line %d", i))
		}
		return out
	}
	log := dashMergeLive(nil, line(1, 10), 0, true)
	log = dashMergeLive(log, line(6, 20), 0, false)
	if !slices.Equal(log, line(1, 20)) {
		t.Fatalf("scrolled screen merged to %q", log)
	}
	changed := append([]string{"Ran 1 command"}, line(12, 25)...)
	if got := dashMergeLive(log, changed, 15, false); !slices.Equal(got[:15], log[:15]) || got[len(got)-1] != "line 25" {
		t.Fatalf("lines on screen changed: %q", got)
	}
}

func TestDashChatFollowsATerminalSessionsOpenTurn(t *testing.T) {
	snap := dashFixture()
	at := slices.IndexFunc(snap.Sessions, func(s dashSession) bool { return s.ID == "web-3" })
	snap.Sessions[at].TerminalHandleID = "pty-web-3"
	ask := dashChatEntry{Kind: "message", Role: "user", Text: "Count the lines in every file"}
	conv := dashConversation{SessionID: "web-3", Mode: sessionModeTUI, Entries: []dashChatEntry{ask}}
	backend := &fakeDashBackend{snap: snap, conv: conv}
	m := newTestDashModel(t, backend, 100, 24)
	clock := dashTestNow
	m.now = func() time.Time { return clock }
	m.selectedID = "web-3"
	m, cmd := dashUpdateCmd(t, m, dashKey("o"))
	m = dashDrain(t, m, cmd)
	if m.term.screen == nil {
		t.Fatal("an open turn should be followed")
	}
	show := func(from, to int) {
		var b strings.Builder
		b.WriteString("\x1b[2J\x1b[H")
		for i := from; i <= to; i++ {
			fmt.Fprintf(&b, "step %03d\r\n", i)
		}
		m.term.screen.write([]byte(b.String()))
		clock = clock.Add(time.Second)
		var cmd tea.Cmd
		m, cmd = dashUpdateCmd(t, m, tea.MouseReleaseMsg{})
		m = dashDrain(t, m, cmd)
	}
	show(1, 30)
	if screen := plainScreen(m); !strings.Contains(screen, "step 030") {
		t.Fatalf("the open turn is not shown:\n%s", screen)
	}

	for range 3 {
		m = dashUpdate(t, m, tea.MouseWheelMsg{Button: tea.MouseWheelUp})
	}
	reading := func() string {
		body := m.renderChatBody(m.mainWidth())
		start := m.chatStart(body)
		return strings.Join(body[start:start+m.chatViewHeight()], "\n")
	}
	before := reading()
	show(20, 60)
	if got := reading(); got != before {
		t.Fatalf("live output moved the transcript from:\n%s\nto:\n%s", before, got)
	}
	m = dashUpdate(t, m, tea.KeyPressMsg{Code: tea.KeyEnd})
	if screen := plainScreen(m); !strings.Contains(screen, "step 060") {
		t.Fatalf("the bottom should follow the turn:\n%s", screen)
	}

	snap.Sessions = slices.Clone(snap.Sessions)
	snap.Sessions[at].Activity.State = "idle"
	m = dashUpdate(t, m, dashSnapshotMsg{snap: snap})
	conv.Entries = []dashChatEntry{ask, {Kind: "message", Role: "assistant", Text: "There are 60."}}
	m = dashUpdate(t, m, dashChatMsg{conv: conv})
	if screen := plainScreen(m); m.term.stop != nil || strings.Contains(screen, "step 060") || !strings.Contains(screen, "There are 60.") {
		t.Fatalf("the saved reply should replace the live turn:\n%s", screen)
	}
}
