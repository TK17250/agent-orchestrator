package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func dashChatFixture() dashConversation {
	return dashConversation{
		Mode:       "chat",
		Harness:    "claude-code",
		Controller: "busy",
		Entries: []dashChatEntry{
			{Kind: "message", Sequence: 1, Role: "user", Origin: "human", Text: "Which queue should we use?"},
			{Kind: "activity", Sequence: 2, ActivityKind: "command", Status: "completed", Summary: "rg queue"},
			{Kind: "message", Sequence: 3, Role: "assistant", Origin: "provider", Text: "Use \x1b[31mSQS\x1b[0m.\n\n\tfunc main() {}"},
			{Kind: "message", Sequence: 4, Role: "user", Origin: "automation", SenderDisplayName: "web-orch", Text: "Status?"},
			{Kind: "activity", Sequence: 5, ActivityKind: "command", Status: "running", Summary: "go test ./..."},
			{Kind: "activity", Sequence: 6, ActivityKind: "file_change", Status: "failed", Summary: "queue.go"},
		},
	}
}

// openTestChat opens the chat for the selected session and loads it.
func openTestChat(t *testing.T, backend *fakeDashBackend, key string) dashModel {
	t.Helper()
	m := newTestDashModel(t, backend, 120, 30)
	m, cmd := dashUpdateCmd(t, m, dashKey(key))
	if m.mode != modeChat {
		t.Fatalf("%s should open the chat, mode %d", key, m.mode)
	}
	return dashDrain(t, m, cmd)
}

func TestDashChatShowsTranscript(t *testing.T) {
	backend := &fakeDashBackend{snap: dashFixture(), conv: dashChatFixture()}
	m := openTestChat(t, backend, "o")
	if !reflect.DeepEqual(backend.convReads, []string{"api-2"}) {
		t.Fatalf("o should read the selected session's chat, reads %v", backend.convReads)
	}
	screen := plainScreen(m)
	for _, want := range []string{
		"Pick a queue   Busy",
		"You",
		"  Which queue should we use?",
		"  Ran: rg queue",
		"claude-code",
		"  Use SQS.",
		"      func main() {}",
		"web-orch",
		"  Status?",
		"  Ran: go test ./... …",
		"  Edited: queue.go (failed)",
		"enter send   esc back   ctrl+x stop   ctrl+j newline   pgup/pgdn scroll   ctrl+g git   ctrl+o orchestrator",
	} {
		if !strings.Contains(screen, want) {
			t.Fatalf("chat missing %q:\n%s", want, screen)
		}
	}
	if strings.Contains(m.render(), "\x1b[31m") {
		t.Fatalf("raw escape sequence from the transcript reached the screen")
	}
	// Order follows the transcript.
	last := -1
	for _, text := range []string{"Which queue", "Use SQS", "Status?", "go test"} {
		idx := strings.Index(screen, text)
		if idx <= last {
			t.Fatalf("%q out of order:\n%s", text, screen)
		}
		last = idx
	}

	m = dashUpdate(t, m, dashKey("esc"))
	if m.mode != modeBrowse || m.selectedID != "api-2" {
		t.Fatalf("esc should return to the board on the same session, mode %d selected %q", m.mode, m.selectedID)
	}
}

func TestDashChatOpensFromDetailsWithEnter(t *testing.T) {
	backend := &fakeDashBackend{snap: dashFixture(), conv: dashConversation{Mode: "chat", Controller: "ready"}}
	m := newTestDashModel(t, backend, 120, 30)
	m = dashUpdate(t, m, dashKey("enter"))
	if !m.detailOpen {
		t.Fatalf("enter should open details first")
	}
	m, cmd := dashUpdateCmd(t, m, dashKey("enter"))
	m = dashDrain(t, m, cmd)
	if m.mode != modeChat || m.chat.SessionID != "api-2" || !strings.Contains(plainScreen(m), "No messages yet") {
		t.Fatalf("enter in details should open the chat:\n%s", plainScreen(m))
	}
}

func TestDashChatSendsAMessage(t *testing.T) {
	backend := &fakeDashBackend{snap: dashFixture(), conv: dashChatFixture()}
	m := openTestChat(t, backend, "o")
	m, cmd := dashUpdateCmd(t, m, dashKey("enter"))
	if cmd != nil || len(backend.chatSent) != 0 {
		t.Fatalf("an empty message must not be sent")
	}
	m = dashType(t, m, "Thanks")
	m, cmd = dashUpdateCmd(t, m, dashKey("enter"))
	if cmd == nil || m.chatCompose.Value() != "" || !strings.Contains(plainScreen(m), "You (sending…)") {
		t.Fatalf("enter should send and echo the message:\n%s", plainScreen(m))
	}
	m, cmd = dashUpdateCmd(t, m, cmd())
	if want := [][2]string{{"api-2", "Thanks"}}; !reflect.DeepEqual(backend.chatSent, want) {
		t.Fatalf("chat sent = %v, want %v", backend.chatSent, want)
	}
	if len(backend.sent) != 0 {
		t.Fatalf("a chat session must not get `ao send` terminal input: %v", backend.sent)
	}
	backend.conv.Entries = append(backend.conv.Entries, dashChatEntry{Kind: "message", Sequence: 7, Role: "user", Origin: "human", Text: "Thanks"})
	m = dashDrain(t, m, cmd)
	screen := plainScreen(m)
	if strings.Contains(screen, "sending…") || !strings.Contains(screen, "  Thanks") {
		t.Fatalf("the transcript should replace the echo after a send:\n%s", screen)
	}
}

func TestDashChatSendFailureKeepsTheText(t *testing.T) {
	backend := &fakeDashBackend{snap: dashFixture(), conv: dashChatFixture(), sendErr: errors.New("session is archived")}
	m := openTestChat(t, backend, "o")
	m = dashType(t, m, "Hello?")
	m, cmd := dashUpdateCmd(t, m, dashKey("enter"))
	m = dashUpdate(t, m, cmd())
	if m.chatCompose.Value() != "Hello?" || !m.flashErr || !strings.Contains(plainScreen(m), "session is archived") ||
		strings.Contains(plainScreen(m), "sending…") {
		t.Fatalf("a failed send should keep the text and show the error:\n%s", plainScreen(m))
	}
}

func TestDashChatTerminalSessionTypesIntoItsTerminal(t *testing.T) {
	backend := &fakeDashBackend{snap: dashFixture(), conv: dashConversation{Mode: sessionModeTUI}}
	m := openTestChat(t, backend, "o")
	screen := plainScreen(m)
	if !strings.Contains(screen, "Terminal") || !strings.Contains(screen, "runs in a terminal") {
		t.Fatalf("a terminal session should say it has no transcript:\n%s", screen)
	}
	m = dashType(t, m, "ls")
	m, cmd := dashUpdateCmd(t, m, dashKey("enter"))
	m = dashUpdate(t, m, cmd())
	if want := [][2]string{{"api-2", "ls"}}; !reflect.DeepEqual(backend.sent, want) || len(backend.chatSent) != 0 {
		t.Fatalf("terminal input should go through `ao send`: sent %v chat %v", backend.sent, backend.chatSent)
	}
	if !strings.Contains(plainScreen(m), "Sent to the session's terminal") {
		t.Fatalf("result missing:\n%s", plainScreen(m))
	}
}

func TestDashChatReadErrorIsShown(t *testing.T) {
	backend := &fakeDashBackend{snap: dashFixture(), convErr: apiResponseError{StatusCode: http.StatusNotFound, ErrorBody: apiError{Code: "SESSION_NOT_FOUND", Message: "session not found"}}}
	m := openTestChat(t, backend, "o")
	if !strings.Contains(plainScreen(m), "Could not read the chat: session not found") {
		t.Fatalf("a failed read should be shown:\n%s", plainScreen(m))
	}
}

func TestDashChatPollsFasterWhileTheAgentWorks(t *testing.T) {
	now := dashTestNow
	backend := &fakeDashBackend{snap: dashFixture(), conv: dashChatFixture()}
	m := openTestChat(t, backend, "o")
	m.now = func() time.Time { return now }
	m.chatLastFetch = now.Add(-dashChatPollBusy)
	if m.chatPollDue() {
		t.Fatalf("a chat should be read less often while agents work")
	}
	m.prefs.SaveResources = dashSaveNever
	if !m.chatPollDue() {
		t.Fatalf("a busy chat should be read every %s", dashChatPollBusy)
	}
	m.chat = dashConversation{SessionID: "api-2", Mode: "chat", Controller: "ready"}
	if m.chatPollDue() {
		t.Fatalf("an idle chat should not be read every second")
	}
	m.chatLastFetch = now.Add(-dashChatPollIdle)
	if !m.chatPollDue() {
		t.Fatalf("an idle chat should still be read every %s", dashChatPollIdle)
	}
	m.chatFetching = true
	if m.chatPollDue() {
		t.Fatalf("a read in flight must not start another")
	}
	// A change event refreshes the board and the open chat together.
	m.chatFetching = false
	before := len(backend.convReads)
	m, cmd := dashUpdateCmd(t, m, dashRefreshMsg{})
	dashDrain(t, m, cmd)
	if len(backend.convReads) != before+1 {
		t.Fatalf("a change should re-read the open chat, reads %v", backend.convReads)
	}
}

func TestDashChatScrollsBack(t *testing.T) {
	conv := dashConversation{Mode: "chat", Controller: "ready"}
	for i := 1; i <= 40; i++ {
		conv.Entries = append(conv.Entries, dashChatEntry{Kind: "message", Sequence: int64(i), Role: "assistant", Text: fmt.Sprintf("line %02d", i)})
	}
	backend := &fakeDashBackend{snap: dashFixture(), conv: conv}
	m := openTestChat(t, backend, "o")
	screen := plainScreen(m)
	if !strings.Contains(screen, "line 40") || strings.Contains(screen, "line 01") || !strings.Contains(screen, "Top   Up   Down   Bottom") {
		t.Fatalf("the chat should start at its newest message:\n%s", screen)
	}
	for range 20 {
		m = dashUpdate(t, m, tea.KeyPressMsg{Code: tea.KeyPgUp})
	}
	screen = plainScreen(m)
	if !strings.Contains(screen, "line 01") || strings.Contains(screen, "line 40") || !strings.Contains(screen, "Top   Up   Down   Bottom") {
		t.Fatalf("pgup should scroll back to the start:\n%s", screen)
	}
	for range 20 {
		m = dashUpdate(t, m, tea.KeyPressMsg{Code: tea.KeyPgDown})
	}
	if m.chatTop != nil || !strings.Contains(plainScreen(m), "line 40") {
		t.Fatal("pgdn should return to the newest message")
	}
}

func TestDashChatRepliesNeverMoveAScrolledTranscript(t *testing.T) {
	entries := func(from, to int) []dashChatEntry {
		var out []dashChatEntry
		for i := from; i <= to; i++ {
			out = append(out, dashChatEntry{Kind: "message", ID: fmt.Sprint(i), Sequence: int64(i), Role: "assistant", Text: fmt.Sprintf("line %03d", i)})
		}
		return out
	}
	backend := &fakeDashBackend{snap: dashFixture(), conv: dashConversation{Mode: "chat", Entries: entries(1, 60)}}
	m := openTestChat(t, backend, "o")
	reading := func(m dashModel) string {
		body := m.renderChatBody(m.mainWidth())
		start := m.chatStart(body)
		return strings.Join(body[start:start+m.chatViewHeight()], "\n")
	}
	m = dashUpdate(t, m, tea.MouseWheelMsg{Button: tea.MouseWheelUp})
	m = dashUpdate(t, m, tea.MouseWheelMsg{Button: tea.MouseWheelUp})
	before := reading(m)

	// The read slides: new replies arrive and the oldest rows, some of them on
	// screen, drop out of it.
	conv := dashConversation{SessionID: m.chat.SessionID, Mode: "chat", Entries: entries(59, 90)}
	conv.Entries[len(conv.Entries)-1].Streaming = true
	m = dashUpdate(t, m, dashChatMsg{conv: conv})
	if got := reading(m); got != before {
		t.Fatalf("new replies moved the transcript from:\n%s\nto:\n%s", before, got)
	}
	screen := plainScreen(m)
	if !strings.Contains(screen, "30 new messages") {
		t.Fatalf("the new messages are not announced:\n%s", screen)
	}

	var x, y int
	for row, line := range strings.Split(screen, "\n") {
		if at := strings.Index(line, "Bottom"); at >= 0 {
			x, y = ansi.StringWidth(line[:at])+2, row
		}
	}
	m = dashUpdate(t, m, tea.MouseClickMsg{Button: tea.MouseLeft, X: x, Y: y})
	if m.chatTop != nil || !strings.Contains(plainScreen(m), "line 090") {
		t.Fatalf("the bottom button at %d,%d did not follow the chat again", x, y)
	}
}

func TestDashCleanBlockKeepsLinesAndDropsControl(t *testing.T) {
	got := dashCleanBlock("a\x1b[2Jb\r\n\tindented\u202e\n\n\x07end  \n\n")
	want := []string{"ab", "    indented", "", "end"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("dashCleanBlock = %q, want %q", got, want)
	}
}

func TestDashBackendConversationAndSendChat(t *testing.T) {
	rec, backend := newDashAPI(t, map[string]func(http.ResponseWriter, *http.Request){
		"GET /api/v1/sessions/web-2/conversation": func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("limit") != fmt.Sprint(dashChatLimit) {
				t.Errorf("conversation query = %q", r.URL.RawQuery)
			}
			_, _ = w.Write([]byte(`{"mode":"chat","harness":"codex","controller":"ready","hasMoreBefore":true,` +
				`"messages":[{"kind":"message","id":"m3","sequence":3,"role":"assistant","origin":"provider","text":"Done","streaming":true},` +
				`{"kind":"message","id":"m1","sequence":1,"role":"user","origin":"human","text":"Go"}],` +
				`"activities":[{"kind":"activity","id":"a2","sequence":2,"activityKind":"command","status":"completed","summary":"make"}]}`))
		},
		"GET /api/v1/sessions/web-3/conversation":           dashReply(http.StatusConflict, `{"error":"conflict","code":"SESSION_MODE_MISMATCH","message":"session runs in tui mode"}`),
		"POST /api/v1/sessions/web-2/conversation/messages": dashReply(http.StatusAccepted, `{}`),
	})
	conv, err := backend.Conversation(context.Background(), "web-2", false)
	if err != nil {
		t.Fatal(err)
	}
	if conv.Mode != "chat" || conv.Harness != "codex" || conv.Controller != "ready" || !conv.HasMoreBefore || len(conv.Entries) != 3 {
		t.Fatalf("conversation = %+v", conv)
	}
	if conv.Entries[0].ID != "m1" || conv.Entries[1].ID != "a2" || conv.Entries[2].ID != "m3" || !conv.Entries[2].Streaming {
		t.Fatalf("entries should be merged oldest first: %+v", conv.Entries)
	}
	if !conv.busy() {
		t.Fatalf("a streaming message makes the chat busy")
	}

	tui, err := backend.Conversation(context.Background(), "web-3", false)
	if err != nil || tui.Mode != sessionModeTUI {
		t.Fatalf("a terminal session should read as tui mode, got %+v, %v", tui, err)
	}

	if err := backend.SendChat(context.Background(), "web-2", "Ship it"); err != nil {
		t.Fatal(err)
	}
	body := rec.bodies["POST /api/v1/sessions/web-2/conversation/messages"]
	if body["text"] != "Ship it" || !strings.HasPrefix(fmt.Sprint(body["clientMessageId"]), "ao-dash-") {
		t.Fatalf("send body = %v", body)
	}
}

func TestDashChatCloseShowsASessionOutsideTheSidebarProject(t *testing.T) {
	snap := dashFixture()
	standalone := dashSession{}
	standalone.ID, standalone.Kind, standalone.DisplayName, standalone.CreatedAt = "ao-1", "worker", "Haiku", dashTestNow
	snap.Sessions = append(snap.Sessions, standalone)
	backend := &fakeDashBackend{snap: snap, conv: dashConversation{Mode: "chat"}}
	m := newTestDashModel(t, backend, 120, 30)
	m = dashUpdate(t, m, dashKey("tab"))
	m = dashUpdate(t, m, dashKey("j")) // API
	m, cmd := m.openChat("ao-1")
	m = dashDrain(t, m, cmd)
	m = dashUpdate(t, m, dashKey("esc"))
	if m.projectCursor != 0 || m.selectedID != "ao-1" {
		t.Fatalf("closing a standalone chat should show all projects on that session, cursor %d selected %q", m.projectCursor, m.selectedID)
	}
}

func TestDashChatWakesAnExitedAgentAndShowsFailures(t *testing.T) {
	resumed, sent := false, 0
	_, backend := newDashAPI(t, map[string]func(http.ResponseWriter, *http.Request){
		"POST /api/v1/sessions/web-2/conversation/messages": func(w http.ResponseWriter, r *http.Request) {
			if !resumed {
				dashReply(http.StatusConflict, `{"error":"conflict","code":"CHAT_CONTROLLER_NOT_READY","message":"not running"}`)(w, r)
				return
			}
			sent++
			dashReply(http.StatusAccepted, `{}`)(w, r)
		},
		"POST /api/v1/sessions/web-2/resume-agent": func(w http.ResponseWriter, r *http.Request) {
			resumed = true
			dashReply(http.StatusOK, `{}`)(w, r)
		},
		"GET /api/v1/sessions/web-2/conversation": dashReply(http.StatusOK, `{"mode":"chat","turns":[{"id":"t1","state":"failed","errorMessage":"Not logged in"},{"id":"t2","state":"completed"}],`+
			`"messages":[{"kind":"message","turnId":"t1","sequence":1,"role":"user","text":"Go"},{"kind":"message","turnId":"t2","sequence":2,"role":"user","text":"Again"}]}`),
	})
	if err := backend.SendChat(context.Background(), "web-2", "Hi"); err != nil || sent != 1 {
		t.Fatalf("a message to an exited agent should start it and arrive once: %v, sent %d", err, sent)
	}
	conv, err := backend.Conversation(context.Background(), "web-2", false)
	if err != nil || len(conv.Entries) != 3 || conv.Entries[1].Kind != dashEntryError {
		t.Fatalf("a failed turn's error should follow its message: %+v, %v", conv.Entries, err)
	}
	m := newTestDashModel(t, &fakeDashBackend{snap: dashFixture(), conv: conv}, 120, 30)
	m, cmd := m.openChat("web-2")
	m = dashDrain(t, m, cmd)
	for i := range m.snap.Sessions {
		if m.snap.Sessions[i].ID == "web-2" {
			m.snap.Sessions[i].ProvisionState, m.snap.Sessions[i].ProvisionError = "failed", "no default branch"
		}
	}
	m.frame.valid = false
	screen := plainScreen(m)
	for _, want := range []string{"The agent stopped: Not logged in", "The agent could not start: no default branch"} {
		if !strings.Contains(screen, want) {
			t.Fatalf("%q is not on screen:\n%s", want, screen)
		}
	}
}

func TestDashGitMergesOnlyAfterConfirmingAndNeverWhenBlocked(t *testing.T) {
	pr := dashPullRequest{URL: "https://github.com/o/r/pull/7", Number: 7, State: "open", HeadSHA: "abc", SourceBranch: "feat/x", TargetBranch: "main"}
	pr.CI.State, pr.Mergeability.State, pr.Review.Decision = "passing", "mergeable", "approved"
	fake := &fakeDashBackend{snap: dashFixture(), git: dashGitState{Loaded: true, PRs: []dashPullRequest{pr}}}
	open := func() dashModel {
		m := newTestDashModel(t, fake, 120, 30)
		m = dashUpdate(t, m, dashSnapshotMsg{snap: fake.snap})
		next, _ := m.beginGit(m.selectedID)
		m = next.(dashModel)
		state := fake.git
		state.SessionID = m.selectedID
		return dashUpdate(t, m, dashGitMsg{state: state})
	}

	m := dashUpdate(t, open(), dashKey("enter"))
	if m.git.confirm == nil || len(fake.prActions) != 0 {
		t.Fatalf("merge did not ask first: %v", fake.prActions)
	}
	if cancelled := dashUpdate(t, m, dashKey("n")); cancelled.busy != "" {
		t.Fatal("any key but y must cancel the merge")
	}
	_, cmd := dashUpdateCmd(t, m, dashKey("y"))
	cmd()
	if !slices.Equal(fake.prActions, []string{"merge squash"}) {
		t.Fatalf("actions = %v", fake.prActions)
	}

	newer := pr
	newer.URL, newer.Number, newer.SourceBranch = "https://github.com/o/r/pull/3", 3, "other"
	moved := dashUpdate(t, open(), dashKey("j"))
	state := dashGitState{SessionID: moved.selectedID, Loaded: true, PRs: []dashPullRequest{newer, pr}}
	moved = dashUpdate(t, moved, dashGitMsg{state: state})
	if on := moved.gitActions()[moved.git.cursor]; on.pr.Number != 7 || on.method != "merge" {
		t.Fatalf("a refresh moved the cursor to %q on PR #%d", on.label, on.pr.Number)
	}

	fake.git.PRs[0].CI.State = "failing"
	m = dashUpdate(t, open(), dashKey("enter"))
	if m.git.confirm != nil || m.busy != "" || !strings.Contains(m.flash, "failing checks") {
		t.Fatalf("a blocked merge went ahead: flash %q", m.flash)
	}
}

func TestDashMergeSendsTheSeenHeadAndRefusesAStack(t *testing.T) {
	pr := dashPullRequest{URL: "https://github.com/o/r/pull/7", Number: 7, HeadSHA: "abc"}
	stack := `{"stack":null}`
	rec, b := newDashAPI(t, map[string]func(http.ResponseWriter, *http.Request){
		"GET /api/v1/prs/7/stack":  func(w http.ResponseWriter, r *http.Request) { dashReply(200, stack)(w, r) },
		"POST /api/v1/prs/7/merge": dashReply(200, `{"ok":true}`),
	})
	if _, err := b.PRAction(context.Background(), pr, prMerge, "rebase"); err != nil {
		t.Fatal(err)
	}
	body := rec.bodies["POST /api/v1/prs/7/merge"]
	if body["expectedHeadSha"] != "abc" || body["method"] != "rebase" || body["prUrl"] != pr.URL {
		t.Fatalf("merge body = %v", body)
	}

	stack = `{"stack":{"open":true,"layers":[{"number":6},{"number":7}]}}`
	sent := len(rec.requests)
	if _, err := b.PRAction(context.Background(), pr, prMerge, "squash"); err == nil {
		t.Fatal("merging a stacked PR would land the layers below it too")
	}
	if len(rec.requests) != sent+1 {
		t.Fatalf("requests = %v", rec.requests[sent:])
	}
}

func dashAsk(t *testing.T, raw string) pendingRequest {
	t.Helper()
	var ask pendingRequest
	if err := json.Unmarshal([]byte(raw), &ask); err != nil {
		t.Fatal(err)
	}
	ask.SessionID = "web-3"
	return ask
}

func TestDashApprovalNeedsTabSoASentMessageNeverApproves(t *testing.T) {
	ask := dashAsk(t, `{"requestId":"r1","activityKind":"approval","status":"pending","summary":"rm -rf build","detail":{"decisions":[{"id":"allow","label":"Allow once"},{"id":"deny","label":"Deny"}]}}`)
	backend := &fakeDashBackend{snap: dashFixture(), conv: dashConversation{Mode: "chat", Controller: "busy"}}
	m := newTestDashModel(t, backend, 120, 30)
	m.selectedID = "web-3"
	press := func(name string) {
		var cmd tea.Cmd
		m, cmd = dashUpdateCmd(t, m, dashKey(name))
		m = dashDrain(t, m, cmd)
	}
	press("o")
	m = dashType(t, m, "go on")
	arrive := func(asks ...pendingRequest) {
		conv := dashConversation{SessionID: "web-3", Mode: "chat", Controller: "busy", Asks: asks}
		backend.conv = conv
		m = dashUpdate(t, m, dashChatMsg{conv: conv})
	}
	arrive(ask)
	press("enter")
	if len(backend.answers) != 0 || len(backend.chatSent) != 1 {
		t.Fatalf("enter in the message box answered %v, sent %v", backend.answers, backend.chatSent)
	}

	// A request that replaces the one being read must be read before it is answered.
	press("tab")
	next := ask
	next.RequestID = "r2"
	arrive(next)
	press("enter")
	if len(backend.answers) != 0 {
		t.Fatalf("enter answered a request that had just appeared: %v", backend.answers)
	}

	press("tab")
	press("down")
	press("enter")
	if len(backend.answers) != 1 || backend.answers[0].Request.RequestID != "r2" || backend.answers[0].DecisionID != "deny" {
		t.Fatalf("answers = %+v, want r2 denied", backend.answers)
	}
	if strings.Contains(plainScreen(m), "Needs your approval") {
		t.Fatal("an answered request is still asked")
	}
}

func TestDashAnswersEveryQuestionOfARequest(t *testing.T) {
	ask := dashAsk(t, `{"requestId":"r1","activityKind":"user_input","status":"pending","detail":{"message":"Setup","schema":{"properties":{
		"question_0":{"type":"string","description":"Queue?","oneOf":[{"const":"sqs","title":"SQS"}]},"question_0_custom":{"type":"string"},
		"question_1":{"type":"array","description":"Regions?","items":{"anyOf":[{"const":"us","title":"US, all"},{"const":"eu","title":"EU"}]}}}}}}`)
	backend := &fakeDashBackend{snap: dashFixture(), conv: dashConversation{Mode: "chat", Controller: "busy", Asks: []pendingRequest{ask}}}
	m := newTestDashModel(t, backend, 120, 30)
	m.selectedID = "web-3"
	press := func(names ...string) {
		for _, name := range names {
			var cmd tea.Cmd
			m, cmd = dashUpdateCmd(t, m, dashKey(name))
			m = dashDrain(t, m, cmd)
		}
	}
	press("o", "tab", "down")
	m = dashType(t, m, "jk")
	press("enter")
	space := tea.KeyPressMsg{Code: tea.KeySpace, Text: " "}
	m = dashUpdate(t, m, space)
	press("down")
	m = dashUpdate(t, m, space)
	press("enter")
	want := map[string]any{"question_0_custom": "jk", "question_1": []any{"us", "eu"}}
	if len(backend.answers) != 1 || backend.answers[0].Action != "accept" || !reflect.DeepEqual(backend.answers[0].Content, want) {
		t.Fatalf("answers = %+v, want %v", backend.answers, want)
	}
}
