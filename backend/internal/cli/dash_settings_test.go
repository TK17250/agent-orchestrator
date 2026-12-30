package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
)

func dashSpace() tea.KeyPressMsg { return tea.KeyPressMsg{Code: tea.KeySpace, Text: " "} }

func TestDashSidebarTogglesWorkersAndChatsWithOrchestrator(t *testing.T) {
	backend := &fakeDashBackend{snap: dashFixture(), conv: dashConversation{Mode: "chat"}}
	m := newTestDashModel(t, backend, 120, 24)
	for _, key := range []string{"tab", "j", "j"} {
		m = dashUpdate(t, m, dashKey(key))
	}
	m = dashUpdate(t, m, dashSpace())
	screen := plainScreen(m)
	if !strings.Contains(screen, "▾ Web app") || !strings.Contains(screen, "    ◐ Fix login redirect") || !strings.Contains(screen, "▸ API") {
		t.Fatalf("space should list the project's workers:\n%s", screen)
	}

	m = dashUpdate(t, m, dashKey("j"))
	if m.selectedID != "web-3" || m.focus != paneProjects {
		t.Fatalf("moving onto a worker row should select it, got %q", m.selectedID)
	}
	m = dashUpdate(t, m, dashKey("enter"))
	if m.mode != modeChat || m.chat.SessionID != "web-3" {
		t.Fatalf("enter on a worker should open its chat")
	}
	m = dashType(t, m, "draft")
	m = dashUpdate(t, m, tea.KeyPressMsg{Code: 'o', Mod: tea.ModCtrl})
	if m.chat.SessionID != "web-orch" || m.chatCompose.Value() != "" {
		t.Fatalf("ctrl+o should open the worker's orchestrator with an empty composer, got %q", m.chat.SessionID)
	}
	if !strings.Contains(plainScreen(m), "Chat · Web app orchestrator") {
		t.Fatalf("orchestrator chat title missing:\n%s", plainScreen(m))
	}
	m, _ = m.openChat("web-3")
	if m.chatCompose.Value() != "draft" {
		t.Fatalf("switching chats lost the unsent text")
	}
	m = dashUpdate(t, m, dashKey("esc"))
	if m.focus != paneProjects || m.sidebarSession != "web-3" {
		t.Fatalf("closing a chat opened from the sidebar should return to it")
	}

	m = dashUpdate(t, m, dashSpace())
	if m.sidebarSession != "" || strings.Contains(plainScreen(m), "▾") {
		t.Fatalf("space on a worker should fold its project:\n%s", plainScreen(m))
	}
	m = dashUpdate(t, m, dashKey("enter"))
	if m.mode != modeChat || m.chat.SessionID != "web-orch" {
		t.Fatalf("enter on a project should open its orchestrator, got %q", m.chat.SessionID)
	}
}

func TestDashStartsAMissingOrchestrator(t *testing.T) {
	backend := &fakeDashBackend{snap: dashFixture(), conv: dashConversation{Mode: "chat"}}
	m := newTestDashModel(t, backend, 120, 24)
	m, cmd := dashUpdateCmd(t, m, dashKey("O"))
	if cmd == nil || m.busy == "" {
		t.Fatalf("O should start the selected session's orchestrator")
	}
	m = dashUpdate(t, m, cmd())
	if !reflect.DeepEqual(backend.orchestrated, []string{"api"}) || m.chat.SessionID != "api-orch" {
		t.Fatalf("started %v, chat %q", backend.orchestrated, m.chat.SessionID)
	}
}

func TestDashThemePickerPreviewsAndSaves(t *testing.T) {
	t.Cleanup(func() { dashApplyTheme(dashThemeTerminal, true) })
	m := newTestDashModel(t, &fakeDashBackend{snap: dashFixture()}, 120, 30)
	m.prefsPath = filepath.Join(t.TempDir(), "dash", dashPrefsFileName)
	m = dashUpdate(t, m, dashKey("t"))
	if !strings.Contains(plainScreen(m), "Tokyo Night") {
		t.Fatalf("t should list the themes:\n%s", plainScreen(m))
	}
	m = dashUpdate(t, m, dashKey("j"))
	if m.canvasBG == nil || m.prefs.Theme != dashThemeTerminal {
		t.Fatalf("highlighting a theme should preview it without choosing it")
	}
	m = dashUpdate(t, m, dashKey("esc"))
	if m.canvasBG != nil {
		t.Fatalf("esc should bring the saved theme back")
	}
	m = dashUpdate(t, m, dashKey("enter"))
	m = dashUpdate(t, m, dashKey("j"))
	m = dashUpdate(t, m, dashKey("enter"))
	if got := loadDashPrefs(m.prefsPath); got.Theme != "orchestrate" || !got.OpenOrchestrator {
		t.Fatalf("saved preferences = %+v", got)
	}
}

func TestDashSettingsSaveAndReportWhatTheDaemonKept(t *testing.T) {
	var saved []string
	row := dashSetting{id: "x", section: "S", label: "Listener", kind: settingToggle, value: dashOff, confirm: "Opens a port.",
		save: func(_ context.Context, v string) error { saved = append(saved, v); return nil }}
	backend := &fakeDashBackend{snap: dashFixture(), settings: []dashSetting{row}}
	m := newTestDashModel(t, backend, 120, 30)
	m = dashUpdate(t, m, dashKey("s"))
	next, cmd := m.showSettingsPage(dashPageMobile)
	m = dashUpdate(t, next.(dashModel), cmd())
	m = dashUpdate(t, m, dashKey("enter"))
	if len(saved) != 0 || !strings.Contains(plainScreen(m), "Opens a port.") {
		t.Fatalf("a setting with a confirmation must ask first:\n%s", plainScreen(m))
	}
	m, cmd = dashUpdateCmd(t, m, dashKey("y"))
	m, cmd = dashUpdateCmd(t, m, cmd())
	m = dashDrain(t, m, cmd)
	if !reflect.DeepEqual(saved, []string{dashOn}) {
		t.Fatalf("saved %v", saved)
	}
	if screen := plainScreen(m); !strings.Contains(screen, "its current value is Off") {
		t.Fatalf("a value the daemon did not keep should be reported:\n%s", screen)
	}
}

func TestDashSettingsRefusesToEditAValueItWouldAlter(t *testing.T) {
	rules := "make:\n\tgo build\n" + strings.Repeat("line\n", 300)
	backend := &fakeDashBackend{snap: dashFixture(), settings: []dashSetting{
		{id: "tabs", label: "Tabs", kind: settingLines, value: rules},
		{id: "long", label: "Long", kind: settingLines, value: strings.Repeat("line\n", 300)},
	}}
	m := newTestDashModel(t, backend, 120, 30)
	m.mode = modeSettings
	next, cmd := m.showSettingsPage(dashPageAgents)
	m = dashUpdate(t, next.(dashModel), cmd())
	m = dashUpdate(t, m, dashKey("enter"))
	if m.settings.edit != editNone || !m.flashErr {
		t.Fatalf("a value with tabs must not open in an editor that replaces them")
	}
	m = dashUpdate(t, m, dashKey("j"))
	m = dashUpdate(t, m, dashKey("enter"))
	if m.settings.edit != editLines {
		t.Fatalf("a long value should open whole")
	}
}

func TestDashProjectSettingsKeepTheRestOfTheConfig(t *testing.T) {
	config := `{"env":{"A":"1=2"},"agentRules":"be nice","worker":{"agent":"codex","agentConfig":{"model":"gpt","permissions":"auto"}},"reviewers":[{"harness":"codex","agentConfig":{"model":"gpt"}}],"routines":[{"id":"r","name":"R","schedule":"daily","instruction":"do"}]}`
	var put struct {
		Config       map[string]any `json:"config"`
		BaseRevision string         `json:"baseRevision"`
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/api/v1/agents/readiness":
			_, _ = io.WriteString(w, `{"agents":[{"id":"codex","label":"Codex","installation":{"state":"installed"}},{"id":"claude-code","label":"Claude Code","installation":{"state":"installed"}},{"id":"amp","label":"Amp","installation":{"state":"missing"}}]}`)
		case r.Method == http.MethodPut:
			_ = json.NewDecoder(r.Body).Decode(&put)
			_, _ = io.WriteString(w, `{"project":{"id":"web"}}`)
		default:
			_, _ = fmt.Fprintf(w, `{"status":"ok","project":{"id":"web","name":"Web","configRevision":"r1","config":%s}}`, config)
		}
	}))
	t.Cleanup(srv.Close)
	cfg := setConfigEnv(t)
	writeRunFileFor(t, cfg, srv)
	backend := httpDashBackend{c: &commandContext{deps: Deps{ProcessAlive: func(int) bool { return true }}.withDefaults()}}
	rows, err := backend.Settings(context.Background(), dashPageProject+"web")
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]dashSetting{}
	for _, row := range rows {
		byID[row.id] = row
	}
	if got := byID["worker"].options; len(got) != 3 {
		t.Fatalf("worker agents = %v, want unset and the two installed", got)
	}
	if err := byID["worker"].save(context.Background(), "claude-code"); err != nil {
		t.Fatal(err)
	}
	var want map[string]any
	_ = json.Unmarshal([]byte(strings.Replace(config, `{"agent":"codex","agentConfig":{"model":"gpt","permissions":"auto"}}`, `{"agent":"claude-code","agentConfig":{"permissions":"auto"}}`, 1)), &want)
	for key, value := range want {
		if !reflect.DeepEqual(put.Config[key], value) {
			t.Errorf("config %s = %v, want %v", key, put.Config[key], value)
		}
	}
	if put.BaseRevision != "r1" {
		t.Errorf("base revision = %q", put.BaseRevision)
	}
	if err := byID["env"].save(context.Background(), "A=1=2\nB= x"); err != nil || !reflect.DeepEqual(put.Config["env"], map[string]any{"A": "1=2", "B": " x"}) {
		t.Errorf("env = %v, err %v", put.Config["env"], err)
	}
}

func TestDashHoldsBackWhileAgentsWork(t *testing.T) {
	m := newTestDashModel(t, &fakeDashBackend{snap: dashFixture()}, 120, 24)
	m.lastFetch = dashTestNow
	if got := m.refreshDelay(); got != dashSaveGap {
		t.Fatalf("with a worker active a change waits %s, want %s", got, dashSaveGap)
	}
	m.lastFetch = dashTestNow.Add(-time.Minute)
	if got := m.refreshDelay(); got != dashDebounce {
		t.Fatalf("the first change after a quiet minute waits %s", got)
	}
	m.lastFetch = dashTestNow
	m = dashUpdate(t, m, tea.BlurMsg{})
	if got := m.refreshDelay(); got != dashSaveGapBackground {
		t.Fatalf("in the background a change waits %s", got)
	}
	m, _ = dashUpdateCmd(t, m, tea.FocusMsg{})
	if !m.refreshing {
		t.Fatalf("coming back should refresh at once")
	}
	m.prefs.SaveResources = dashSaveNever
	if got := m.refreshDelay(); got != dashDebounce {
		t.Fatalf("with saving off a change waits %s", got)
	}
}

func TestDashPRCacheReadsUnchangedPRsOnce(t *testing.T) {
	reads, ci := 0, "pending"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		reads++
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"prs":[{"number":1,"ci":{"state":%q}}]}`, ci)
	}))
	t.Cleanup(srv.Close)
	cfg := setConfigEnv(t)
	writeRunFileFor(t, cfg, srv)
	now := dashTestNow
	backend := httpDashBackend{prs: &dashPRCache{}, c: &commandContext{deps: Deps{
		ProcessAlive: func(int) bool { return true }, Now: func() time.Time { return now },
	}.withDefaults()}}
	read := func(facts string) string {
		t.Helper()
		out, err := backend.prSummaries(context.Background(), []sessionDTO{{ID: "a", PRs: []sessionPRDTO{{Number: 1, CI: facts}}}})
		if err != nil {
			t.Fatal(err)
		}
		return out["a"][0].CI.State
	}
	read("pending")
	read("pending")
	if reads != 1 {
		t.Fatalf("an unchanged PR was read %d times", reads)
	}
	ci = "passing"
	if got := read("passing"); got != "passing" || reads != 2 {
		t.Fatalf("a changed PR should be read again: %s after %d reads", got, reads)
	}
	now = now.Add(dashPRCacheTTL)
	read("passing")
	if reads != 3 {
		t.Fatalf("a summary should expire, reads %d", reads)
	}
}
