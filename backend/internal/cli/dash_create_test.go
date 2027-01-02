package cli

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
)

// dashDrain runs cmd and feeds the dashboard messages it produces back into
// the model. Commands that do not answer at once (cursor blinks, ticks) are
// skipped.
func dashDrain(t *testing.T, m dashModel, cmd tea.Cmd) dashModel {
	t.Helper()
	for _, msg := range dashCollect(cmd) {
		m = dashUpdate(t, m, msg)
	}
	return m
}

func dashCollect(cmd tea.Cmd) []tea.Msg {
	if cmd == nil {
		return nil
	}
	ch := make(chan tea.Msg, 1)
	go func() { ch <- cmd() }()
	var msg tea.Msg
	select {
	case msg = <-ch:
	case <-time.After(200 * time.Millisecond):
		return nil
	}
	switch msg := msg.(type) {
	case tea.BatchMsg:
		var out []tea.Msg
		for _, c := range msg {
			out = append(out, dashCollect(c)...)
		}
		return out
	case dashSnapshotMsg, dashDetailMsg, dashActionMsg, dashProjectAddedMsg, dashChatStartedMsg, dashChatMsg, dashChatSentMsg, dashSettingsMsg, dashOverviewMsg, dashLiveMsg,
		dashAnsweredMsg, dashChangesMsg, dashPatchMsg, dashArchiveMsg, dashArchiveDoneMsg, dashInboxMsg, dashInboxDoneMsg, dashAgentsMsg, dashModelsMsg:
		return []tea.Msg{msg}
	}
	return nil
}

func dashShiftTab() tea.KeyPressMsg { return tea.KeyPressMsg{Code: tea.KeyTab, Mod: tea.ModShift} }
func dashArrow(code rune) tea.KeyPressMsg {
	return tea.KeyPressMsg{Code: code}
}

func TestDashAddProjectCreatesNewFolder(t *testing.T) {
	backend := &fakeDashBackend{snap: dashFixture()}
	backend.addRes = func(dashAddProjectRequest) (dashAddProjectResult, error) {
		// The next refresh lists the new project and its orchestrator.
		backend.snap.Projects = append(backend.snap.Projects, projectSummary{ID: "new-app", Name: "New app"})
		return dashAddProjectResult{ProjectID: "new-app", Path: "/code/new-app", OrchestratorID: "new-app-orchestrator"}, nil
	}
	m := newTestDashModel(t, backend, 120, 30)
	m = dashUpdate(t, m, dashKey("a"))
	screen := plainScreen(m)
	for _, want := range []string{"Add project", "Create new project", "New folder", "Its orchestrator starts once it is added"} {
		if !strings.Contains(screen, want) {
			t.Fatalf("a should open the add-project form with %q:\n%s", want, screen)
		}
	}
	if m.mode != modeAddProject || m.addField != addFieldPath {
		t.Fatalf("the form should start on the folder field, got mode %d field %d", m.mode, m.addField)
	}
	m = dashType(t, m, "~/code/new-app")
	m, cmd := dashUpdateCmd(t, m, dashKey("enter"))
	if cmd == nil || m.mode != modeBrowse || !strings.Contains(plainScreen(m), "Creating project…") {
		t.Fatalf("enter should submit and show progress:\n%s", plainScreen(m))
	}
	m = dashDrain(t, m, cmd)
	if want := []dashAddProjectRequest{{Source: projectSourceNew, Path: "~/code/new-app"}}; !reflect.DeepEqual(backend.addReqs, want) {
		t.Fatalf("add requests = %+v, want %+v", backend.addReqs, want)
	}
	if !strings.Contains(plainScreen(m), "Added project new-app; orchestrator new-app-orchestrator") {
		t.Fatalf("result missing:\n%s", plainScreen(m))
	}
	// The sidebar moves to the new project once a refresh lists it.
	m = dashDrain(t, m, m.fetchSnapshot())
	projects := m.projects()
	if m.projectCursor == 0 || projects[m.projectCursor-1].ID != "new-app" {
		t.Fatalf("sidebar should select the new project, cursor %d", m.projectCursor)
	}
}

func TestDashAddProjectRequiresAFolder(t *testing.T) {
	backend := &fakeDashBackend{snap: dashFixture()}
	m := newTestDashModel(t, backend, 120, 30)
	m = dashUpdate(t, m, dashKey("a"))
	m, cmd := dashUpdateCmd(t, m, dashKey("enter"))
	if m.mode != modeAddProject || len(backend.addReqs) != 0 || !strings.Contains(plainScreen(m), "A folder is required") {
		t.Fatalf("an empty folder must not be submitted:\n%s", plainScreen(m))
	}
	_ = cmd
	m = dashUpdate(t, m, dashKey("esc"))
	if m.mode != modeBrowse {
		t.Fatalf("esc should close the form")
	}
}

func TestDashAddProjectOpensFolderAndAsksBeforeGitInit(t *testing.T) {
	backend := &fakeDashBackend{snap: dashFixture()}
	backend.addRes = func(req dashAddProjectRequest) (dashAddProjectResult, error) {
		if !req.InitGit {
			return dashAddProjectResult{Path: "/code/scratch", NeedsGitInit: true, Problem: "Orchestrator needs a Git repository with an initial commit"}, nil
		}
		return dashAddProjectResult{ProjectID: "scratch", OrchestratorID: "scratch-orchestrator"}, nil
	}
	m := newTestDashModel(t, backend, 120, 30)
	m = dashUpdate(t, m, dashKey("a"))
	m = dashUpdate(t, m, dashShiftTab()) // to the source picker
	if m.addField != addFieldSource {
		t.Fatalf("shift+tab should reach the source picker, field %d", m.addField)
	}
	m = dashUpdate(t, m, dashArrow(tea.KeyRight))
	if m.addSource != projectSourceFolder || !strings.Contains(plainScreen(m), "‹ Open existing folder ›") {
		t.Fatalf("→ should choose an existing folder:\n%s", plainScreen(m))
	}
	m = dashUpdate(t, m, dashKey("tab"))
	m = dashType(t, m, "/code/scratch")
	m, cmd := dashUpdateCmd(t, m, dashKey("enter"))
	if !strings.Contains(plainScreen(m), "Adding project…") {
		t.Fatalf("opening a folder should show progress:\n%s", plainScreen(m))
	}
	m = dashDrain(t, m, cmd)
	screen := plainScreen(m)
	if m.mode != modeAddProject || !m.addConfirmInit || !strings.Contains(screen, "Initialize Git in /code/scratch?") ||
		!strings.Contains(screen, "needs a Git repository") {
		t.Fatalf("a folder without Git should ask first:\n%s", screen)
	}

	// Saying no leaves the folder alone.
	no := dashUpdate(t, m, dashKey("n"))
	if no.mode != modeBrowse || len(backend.addReqs) != 1 || !strings.Contains(plainScreen(no), "Git was not initialized") {
		t.Fatalf("n should cancel without a second request:\n%s", plainScreen(no))
	}

	m, cmd = dashUpdateCmd(t, m, dashKey("y"))
	if !strings.Contains(plainScreen(m), "Creating project…") {
		t.Fatalf("y should initialize and add:\n%s", plainScreen(m))
	}
	m = dashDrain(t, m, cmd)
	if len(backend.addReqs) != 2 || !backend.addReqs[1].InitGit || backend.addReqs[1].Source != projectSourceFolder || backend.addReqs[1].Path != "/code/scratch" {
		t.Fatalf("second request should initialize Git: %+v", backend.addReqs)
	}
	if !strings.Contains(plainScreen(m), "Added project scratch") {
		t.Fatalf("result missing:\n%s", plainScreen(m))
	}
}

func TestDashAddProjectClonesFromGitURL(t *testing.T) {
	backend := &fakeDashBackend{snap: dashFixture()}
	backend.addRes = func(dashAddProjectRequest) (dashAddProjectResult, error) {
		return dashAddProjectResult{ProjectID: "repo", Reused: true, OrchestratorErr: errors.New("agent codex is not installed")}, nil
	}
	m := newTestDashModel(t, backend, 120, 30)
	m = dashUpdate(t, m, dashKey("a"))
	m = dashUpdate(t, m, dashShiftTab())
	m = dashUpdate(t, m, dashArrow(tea.KeyLeft)) // wraps to the last source
	if m.addSource != projectSourceClone || !strings.Contains(plainScreen(m), "Git URL") || !strings.Contains(plainScreen(m), "Clone into") {
		t.Fatalf("← from the first source should wrap to clone:\n%s", plainScreen(m))
	}
	m = dashUpdate(t, m, dashKey("tab"))
	if m.addField != addFieldURL {
		t.Fatalf("clone should ask for the URL first, field %d", m.addField)
	}
	m = dashUpdate(t, m, dashKey("tab"))
	m = dashType(t, m, "~/code")
	m, _ = dashUpdateCmd(t, m, dashKey("enter"))
	if len(backend.addReqs) != 0 || m.addField != addFieldURL || !strings.Contains(plainScreen(m), "A Git URL is required") {
		t.Fatalf("a clone without a URL must not be submitted:\n%s", plainScreen(m))
	}
	m = dashType(t, m, "https://github.com/acme/repo.git")
	m = dashUpdate(t, m, dashKey("enter")) // to the folder field
	m, cmd := dashUpdateCmd(t, m, dashKey("enter"))
	if !strings.Contains(plainScreen(m), "Cloning…") {
		t.Fatalf("clone should show progress:\n%s", plainScreen(m))
	}
	m = dashDrain(t, m, cmd)
	want := []dashAddProjectRequest{{Source: projectSourceClone, Path: "~/code", RemoteURL: "https://github.com/acme/repo.git"}}
	if !reflect.DeepEqual(backend.addReqs, want) {
		t.Fatalf("add requests = %+v, want %+v", backend.addReqs, want)
	}
	if !m.flashErr || !strings.Contains(plainScreen(m), "Opened project repo; its orchestrator did not start: agent codex is not installed") {
		t.Fatalf("an orchestrator that did not start should be reported as an error:\n%s", plainScreen(m))
	}
}

func TestDashAddProjectReportsDaemonErrors(t *testing.T) {
	backend := &fakeDashBackend{snap: dashFixture()}
	backend.addRes = func(dashAddProjectRequest) (dashAddProjectResult, error) {
		return dashAddProjectResult{}, apiResponseError{StatusCode: http.StatusConflict, ErrorBody: apiError{Code: "PATH_EXISTS", Message: "A folder with this name already exists."}}
	}
	m := newTestDashModel(t, backend, 120, 30)
	m = dashUpdate(t, m, dashKey("a"))
	m = dashType(t, m, "/code/web")
	m, cmd := dashUpdateCmd(t, m, dashKey("enter"))
	m = dashDrain(t, m, cmd)
	if !m.flashErr || !strings.Contains(plainScreen(m), "already exists") || m.busy != "" {
		t.Fatalf("a daemon error should be shown:\n%s", plainScreen(m))
	}
}

func TestDashNewChatInSelectedProjectOpensTheChat(t *testing.T) {
	backend := &fakeDashBackend{snap: dashFixture(), chatID: "web-5"}
	m := newTestDashModel(t, backend, 120, 30)
	m = dashUpdate(t, m, dashKey("tab"))
	m = dashUpdate(t, m, dashKey("j"))
	m = dashUpdate(t, m, dashKey("j")) // Web app
	m = dashUpdate(t, m, dashKey("c"))
	screen := plainScreen(m)
	if m.mode != modeNewChat || m.newChatField != chatFieldMessage || !strings.Contains(screen, "New chat") || !strings.Contains(screen, "Web app") {
		t.Fatalf("c should open the new-chat form on the message, in the sidebar's project:\n%s", screen)
	}
	m, cmd := dashUpdateCmd(t, m, dashKey("enter"))
	if len(backend.chats) != 0 || !strings.Contains(plainScreen(m), "Write the first message") {
		t.Fatalf("an empty chat must not start:\n%s", plainScreen(m))
	}
	_ = cmd
	m = dashType(t, m, "Add dark mode")
	m, cmd = dashUpdateCmd(t, m, dashKey("enter"))
	if !strings.Contains(plainScreen(m), "Starting chat…") {
		t.Fatalf("new chat should show progress:\n%s", plainScreen(m))
	}
	m, cmd = dashUpdateCmd(t, m, cmd())
	if want := [][3]string{{"web", "", "Add dark mode"}}; !reflect.DeepEqual(backend.chats, want) {
		t.Fatalf("chats = %v, want %v", backend.chats, want)
	}
	if m.mode != modeChat || m.chat.SessionID != "web-5" || m.selectedID != "web-5" {
		t.Fatalf("the new chat should open (mode %d, chat %q, selected %q)", m.mode, m.chat.SessionID, m.selectedID)
	}
	if m.focus != paneSessions {
		t.Fatalf("a chat started from the projects pane should come back to the sessions pane")
	}
	dashDrain(t, m, cmd)
	if len(backend.convReads) == 0 || backend.convReads[0] != "web-5" {
		t.Fatalf("the chat should read its transcript, reads %v", backend.convReads)
	}
}

func TestDashNewChatStandaloneNeedsAnAgent(t *testing.T) {
	backend := &fakeDashBackend{snap: dashFixture(), chatID: "ao-7"}
	m := newTestDashModel(t, backend, 120, 30)
	m = dashUpdate(t, m, dashKey("c"))
	if m.newChatTarget != "api" {
		t.Fatalf("with all projects in view, the chat goes to the selected session's project, got %q", m.newChatTarget)
	}
	m = dashUpdate(t, m, dashShiftTab())
	m = dashUpdate(t, m, dashShiftTab())
	if m.newChatField != chatFieldTarget {
		t.Fatalf("shift+tab twice should reach the project picker, field %d", m.newChatField)
	}
	m = dashUpdate(t, m, dashArrow(tea.KeyLeft)) // wraps to standalone
	screen := plainScreen(m)
	if m.newChatTarget != dashChatStandalone || !strings.Contains(screen, "Standalone (no project)") {
		t.Fatalf("← should wrap to a standalone chat:\n%s", screen)
	}
	if got := m.newChatAgent.Value(); got != "claude-code" {
		t.Fatalf("a standalone chat should default to the newest session's agent, got %q", got)
	}
	m = dashUpdate(t, m, dashKey("tab"))
	m.newChatAgent.SetValue("")
	m = dashUpdate(t, m, dashKey("tab"))
	m = dashType(t, m, "Write a haiku")
	m, _ = dashUpdateCmd(t, m, dashKey("enter"))
	if len(backend.chats) != 0 || m.newChatField != chatFieldAgent || !strings.Contains(plainScreen(m), "A standalone chat needs an agent") {
		t.Fatalf("a standalone chat without an agent must not start:\n%s", plainScreen(m))
	}
	m = dashType(t, m, "codex")
	m = dashUpdate(t, m, dashKey("tab"))
	m, cmd := dashUpdateCmd(t, m, dashKey("enter"))
	m = dashDrain(t, m, cmd)
	if want := [][3]string{{"", "codex", "Write a haiku"}}; !reflect.DeepEqual(backend.chats, want) {
		t.Fatalf("chats = %v, want %v", backend.chats, want)
	}
	if m.mode != modeChat || m.chat.SessionID != "ao-7" {
		t.Fatalf("the standalone chat should open, mode %d chat %q", m.mode, m.chat.SessionID)
	}
}

func TestDashNewChatFailureStaysOnBoard(t *testing.T) {
	backend := &fakeDashBackend{snap: dashFixture(), chatErr: errors.New("agent not signed in")}
	m := newTestDashModel(t, backend, 120, 30)
	m = dashUpdate(t, m, dashKey("c"))
	m = dashType(t, m, "Hello")
	m, cmd := dashUpdateCmd(t, m, dashKey("enter"))
	m = dashDrain(t, m, cmd)
	if m.mode != modeBrowse || !m.flashErr || !strings.Contains(plainScreen(m), "agent not signed in") {
		t.Fatalf("a failed chat should stay on the board with the error:\n%s", plainScreen(m))
	}
}

// dashAPIRecorder is a fake daemon that answers by method and path and
// records each request body.
type dashAPIRecorder struct {
	mu       sync.Mutex
	requests []string
	bodies   map[string]map[string]any
}

func newDashAPI(t *testing.T, routes map[string]func(w http.ResponseWriter, r *http.Request)) (*dashAPIRecorder, httpDashBackend) {
	t.Helper()
	cfg := setConfigEnv(t)
	rec := &dashAPIRecorder{bodies: map[string]map[string]any{}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.Method + " " + r.URL.Path
		rec.mu.Lock()
		rec.requests = append(rec.requests, key)
		if r.Body != nil {
			raw, _ := io.ReadAll(r.Body)
			var body map[string]any
			if json.Unmarshal(raw, &body) == nil {
				rec.bodies[key] = body
			}
		}
		rec.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if h, ok := routes[key]; ok {
			h(w, r)
			return
		}
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, `{"error":"not_found","code":"NOT_FOUND","message":"no route `+key+`"}`)
	}))
	t.Cleanup(srv.Close)
	writeRunFileFor(t, cfg, srv)
	return rec, httpDashBackend{c: &commandContext{deps: Deps{ProcessAlive: func(int) bool { return true }}.withDefaults()}}
}

func dashReply(status int, body string) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}
}

func TestDashBackendAddProjectCreatesRegistersAndStartsOrchestrator(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "new-app")
	rec, backend := newDashAPI(t, map[string]func(http.ResponseWriter, *http.Request){
		"POST /api/v1/projects/initialize": dashReply(http.StatusOK, `{"path":"`+dir+`"}`),
		"POST /api/v1/projects":            dashReply(http.StatusCreated, `{"project":{"id":"new-app","path":"`+dir+`"}}`),
		"POST /api/v1/orchestrators":       dashReply(http.StatusCreated, `{"orchestrator":{"id":"new-app-orchestrator"}}`),
	})
	res, err := backend.AddProject(context.Background(), dashAddProjectRequest{Source: projectSourceNew, Path: dir})
	if err != nil {
		t.Fatal(err)
	}
	if res.ProjectID != "new-app" || res.OrchestratorID != "new-app-orchestrator" || res.Reused || res.OrchestratorErr != nil {
		t.Fatalf("result = %+v", res)
	}
	want := []string{"POST /api/v1/projects/initialize", "POST /api/v1/projects", "POST /api/v1/orchestrators"}
	if !reflect.DeepEqual(rec.requests, want) {
		t.Fatalf("requests = %v, want %v", rec.requests, want)
	}
	init := rec.bodies["POST /api/v1/projects/initialize"]
	if init["path"] != dir || init["create"] != true || !strings.HasPrefix(init["createId"].(string), "dash-") {
		t.Fatalf("initialize body = %v", init)
	}
	if got := rec.bodies["POST /api/v1/projects"]["path"]; got != dir {
		t.Fatalf("register path = %v", got)
	}
	if got := rec.bodies["POST /api/v1/orchestrators"]["projectId"]; got != "new-app" {
		t.Fatalf("orchestrator project = %v", got)
	}
}

func TestDashBackendAddProjectFolderWithoutGitAsksThenInitializes(t *testing.T) {
	dir := t.TempDir()
	registered := false
	rec, backend := newDashAPI(t, map[string]func(http.ResponseWriter, *http.Request){
		"POST /api/v1/projects/initialize": func(w http.ResponseWriter, _ *http.Request) {
			registered = true
			_, _ = io.WriteString(w, `{"path":"`+dir+`"}`)
		},
		"POST /api/v1/projects": func(w http.ResponseWriter, _ *http.Request) {
			if !registered {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, `{"error":"invalid","code":"NOT_A_GIT_REPO","message":"Orchestrator needs a Git repository with an initial commit before it can create agent workspaces."}`)
				return
			}
			_, _ = io.WriteString(w, `{"project":{"id":"scratch","path":"`+dir+`"}}`)
		},
		"POST /api/v1/orchestrators": dashReply(http.StatusCreated, `{"orchestrator":{"id":"scratch-orchestrator"}}`),
	})
	res, err := backend.AddProject(context.Background(), dashAddProjectRequest{Source: projectSourceFolder, Path: dir})
	if err != nil {
		t.Fatal(err)
	}
	if !res.NeedsGitInit || res.ProjectID != "" || !strings.Contains(res.Problem, "initial commit") {
		t.Fatalf("a folder without Git should ask, got %+v", res)
	}
	if !reflect.DeepEqual(rec.requests, []string{"POST /api/v1/projects"}) {
		t.Fatalf("nothing but the refused register should run before asking: %v", rec.requests)
	}

	res, err = backend.AddProject(context.Background(), dashAddProjectRequest{Source: projectSourceFolder, Path: dir, InitGit: true})
	if err != nil {
		t.Fatal(err)
	}
	if res.ProjectID != "scratch" || res.OrchestratorID != "scratch-orchestrator" {
		t.Fatalf("result = %+v", res)
	}
	init := rec.bodies["POST /api/v1/projects/initialize"]
	if init["path"] != dir || init["create"] != nil {
		t.Fatalf("initializing an existing folder must not ask the daemon to create it: %v", init)
	}
}

func TestDashBackendAddProjectReusesARegisteredFolder(t *testing.T) {
	dir := t.TempDir()
	rec, backend := newDashAPI(t, map[string]func(http.ResponseWriter, *http.Request){
		"POST /api/v1/projects": func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusConflict)
			_, _ = io.WriteString(w, `{"error":"conflict","code":"PATH_ALREADY_REGISTERED","message":"A project at this path is already registered"}`)
		},
		"GET /api/v1/projects":       dashReply(http.StatusOK, `{"projects":[{"id":"web","path":"`+dir+`"}]}`),
		"GET /api/v1/projects/web":   dashReply(http.StatusOK, `{"status":"ok","project":{"id":"web","path":"`+dir+`"}}`),
		"POST /api/v1/orchestrators": dashReply(http.StatusOK, `{"orchestrator":{"id":"web-orchestrator"}}`),
	})
	res, err := backend.AddProject(context.Background(), dashAddProjectRequest{Source: projectSourceFolder, Path: dir})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Reused || res.ProjectID != "web" || res.OrchestratorID != "web-orchestrator" {
		t.Fatalf("an already registered folder should be reused: %+v (requests %v)", res, rec.requests)
	}
}

func TestDashBackendAddProjectClonesAndReportsOrchestratorFailure(t *testing.T) {
	parent := t.TempDir()
	rec, backend := newDashAPI(t, map[string]func(http.ResponseWriter, *http.Request){
		"POST /api/v1/projects/clone": dashReply(http.StatusCreated, `{"project":{"id":"repo","path":"`+parent+`/repo"}}`),
		"POST /api/v1/orchestrators": dashReply(http.StatusInternalServerError,
			`{"error":"internal","code":"AGENT_UNAVAILABLE","message":"agent codex is not installed"}`),
	})
	res, err := backend.AddProject(context.Background(), dashAddProjectRequest{Source: projectSourceClone, Path: parent, RemoteURL: " https://github.com/acme/repo.git "})
	if err != nil {
		t.Fatal(err)
	}
	if res.ProjectID != "repo" || res.OrchestratorErr == nil || !strings.Contains(res.OrchestratorErr.Error(), "agent codex is not installed") {
		t.Fatalf("result = %+v", res)
	}
	body := rec.bodies["POST /api/v1/projects/clone"]
	if body["remoteUrl"] != "https://github.com/acme/repo.git" || body["destinationParent"] != parent {
		t.Fatalf("clone body = %v", body)
	}

	if _, err := backend.AddProject(context.Background(), dashAddProjectRequest{Source: projectSourceClone, Path: parent}); err == nil || !strings.Contains(err.Error(), "Git URL") {
		t.Fatalf("clone without a URL = %v", err)
	}
	if _, err := backend.AddProject(context.Background(), dashAddProjectRequest{Source: projectSourceNew, Path: "  "}); err == nil || !strings.Contains(err.Error(), "folder is required") {
		t.Fatalf("empty folder = %v", err)
	}
}

func TestDashBackendNewChatDelegatesOrStartsStandalone(t *testing.T) {
	rec, backend := newDashAPI(t, map[string]func(http.ResponseWriter, *http.Request){
		"POST /api/v1/orchestrators/delegate": dashReply(http.StatusAccepted, `{"workerId":"web-9"}`),
		"POST /api/v1/sessions":               dashReply(http.StatusCreated, `{"session":{"id":"ao-3","status":"working"}}`),
	})
	id, err := backend.NewChat(context.Background(), "web", "", "  Add dark mode  ")
	if err != nil || id != "web-9" {
		t.Fatalf("project chat = %q, %v", id, err)
	}
	delegate := rec.bodies["POST /api/v1/orchestrators/delegate"]
	if delegate["projectId"] != "web" || delegate["brief"] != "Add dark mode" || delegate["agent"] != nil ||
		!strings.HasPrefix(delegate["clientRequestId"].(string), "ao-task-") {
		t.Fatalf("delegate body = %v", delegate)
	}

	id, err = backend.NewChat(context.Background(), dashChatStandalone, "codex", "Write a haiku\nabout Go")
	if err != nil || id != "ao-3" {
		t.Fatalf("standalone chat = %q, %v", id, err)
	}
	spawn := rec.bodies["POST /api/v1/sessions"]
	if spawn["kind"] != "worker" || spawn["harness"] != "codex" || spawn["projectId"] != nil ||
		spawn["prompt"] != "Write a haiku\nabout Go" || spawn["displayName"] != "Write a haiku" {
		t.Fatalf("standalone spawn body = %v", spawn)
	}
	if _, err := backend.NewChat(context.Background(), dashChatStandalone, "", "hi"); err == nil {
		t.Fatalf("a standalone chat without an agent should fail")
	}
}

func TestDashChatName(t *testing.T) {
	if got := dashChatName("\x1b[31mFix\x1b[0m the build\nmore"); got != "Fix the build" {
		t.Fatalf("name = %q", got)
	}
	if got := dashChatName("   "); got != "Standalone chat" {
		t.Fatalf("empty name = %q", got)
	}
	long := strings.Repeat("x", maxDisplayNameLen+10)
	if got := []rune(dashChatName(long)); len(got) != maxDisplayNameLen || got[len(got)-1] != '…' {
		t.Fatalf("long name = %d runes", len(got))
	}
}

func TestDashPickersIgnoreTypedLetters(t *testing.T) {
	backend := &fakeDashBackend{snap: dashFixture()}
	m := newTestDashModel(t, backend, 120, 30)
	m = dashUpdate(t, m, dashKey("a"))
	m = dashUpdate(t, m, dashShiftTab())
	m = dashType(t, m, "hello world")
	if m.addSource != projectSourceNew || m.addPath.Value() != "" {
		t.Fatalf("letters on the source picker must change nothing, source %d path %q", m.addSource, m.addPath.Value())
	}
	m = dashUpdate(t, m, dashKey("esc"))
	m = dashUpdate(t, m, dashKey("c"))
	m = dashUpdate(t, m, dashShiftTab())
	m = dashUpdate(t, m, dashShiftTab())
	target := m.newChatTarget
	m = dashType(t, m, "hjkl ")
	if m.newChatTarget != target {
		t.Fatalf("letters on the project picker must not change it, %q -> %q", target, m.newChatTarget)
	}
}
