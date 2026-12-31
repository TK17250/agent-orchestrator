package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
)

const (
	dashPrefsFileName = "prefs.json"

	dashSaveWhileWorking = "working"
	dashSaveAlways       = "always"
	dashSaveNever        = "never"
)

// dashPrefs are the dashboard's own preferences, kept in <data dir>/dash/prefs.json.
type dashPrefs struct {
	Theme      string `json:"theme"`
	Appearance string `json:"appearance"`
	// OpenOrchestrator makes enter on a project open its orchestrator's chat.
	OpenOrchestrator bool `json:"openOrchestrator"`
	// Board shows sessions as the desktop app's board instead of a list.
	Board bool `json:"board"`
	// ChatMouse has the chat take the mouse, for scrolling and its buttons.
	ChatMouse      bool     `json:"chatMouse"`
	SaveResources  string   `json:"saveResources"`
	SleepIdleChats bool     `json:"sleepIdleChats"`
	Expanded       []string `json:"expandedProjects,omitempty"`
}

func defaultDashPrefs() dashPrefs {
	return dashPrefs{
		Theme:            dashThemeTerminal,
		Appearance:       dashAppearanceSystem,
		OpenOrchestrator: true,
		ChatMouse:        true,
		SaveResources:    dashSaveWhileWorking,
	}
}

// loadDashPrefs reads saved preferences; a missing or damaged file means defaults.
func loadDashPrefs(path string) dashPrefs {
	prefs := defaultDashPrefs()
	raw, err := os.ReadFile(path) // #nosec G304 -- path is under the AO data directory.
	if err != nil || json.Unmarshal(raw, &prefs) != nil {
		return defaultDashPrefs()
	}
	if _, ok := dashThemeByID(prefs.Theme); !ok {
		prefs.Theme = dashThemeTerminal
	}
	if !slices.Contains([]string{dashAppearanceDark, dashAppearanceLight}, prefs.Appearance) {
		prefs.Appearance = dashAppearanceSystem
	}
	if !slices.Contains([]string{dashSaveAlways, dashSaveNever}, prefs.SaveResources) {
		prefs.SaveResources = dashSaveWhileWorking
	}
	return prefs
}

func saveDashPrefs(path string, prefs dashPrefs) error {
	raw, err := json.MarshalIndent(prefs, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), dashPrefsFileName+".*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	_, err = tmp.Write(raw)
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// savePrefs stores the preferences; without a path (tests) they stay in memory.
func (m *dashModel) savePrefs() {
	if m.prefsPath == "" {
		return
	}
	if err := saveDashPrefs(m.prefsPath, m.prefs); err != nil {
		m.setFlash("Could not save dashboard preferences: "+err.Error(), true)
	}
}
