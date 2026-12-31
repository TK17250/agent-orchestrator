package cli

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"charm.land/bubbles/v2/textarea"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

type dashSettingsEdit int

const (
	editNone dashSettingsEdit = iota
	editPick
	editText
	editLines
	editConfirm
)

const (
	dashSettingTheme            = "theme"
	dashSettingAppearance       = "appearance"
	dashSettingOpenOrchestrator = "openOrchestrator"
	dashSettingBoard            = "board"
	dashSettingChatMouse        = "chatMouse"
	dashSettingSaveResources    = "saveResources"
	dashSettingSleepIdleChats   = "sleepIdleChats"

	dashSettingsFooterLines = 4
)

type dashSettingsPage struct{ id, label string }

// dashSettingsState is the settings view.
type dashSettingsState struct {
	page    string
	nav     bool // the page list has the keyboard
	cursor  int
	rows    []dashSetting
	loaded  bool
	err     error
	saving  bool
	edit    dashSettingsEdit
	pick    int
	input   textinput.Model
	area    textarea.Model
	problem string
	// seq drops a page read that a newer one replaced.
	seq int
	// wantID and wantValue check that the daemon kept what was just saved.
	wantID, wantValue string
}

type (
	dashSettingsMsg struct {
		seq  int
		rows []dashSetting
		err  error
	}
	dashSettingSavedMsg struct {
		page, id, label, value string
		err                    error
	}
)

func newDashSettingsState() dashSettingsState {
	area := newDashTextarea("")
	area.Prompt = ""
	area.MaxHeight = 0
	area.CharLimit = 0
	return dashSettingsState{page: dashPageGeneral, input: newDashInput("Empty"), area: area}
}

func (m dashModel) settingsPages() []dashSettingsPage {
	projects := m.projects()
	pages := make([]dashSettingsPage, 0, 6+len(projects))
	pages = append(pages, []dashSettingsPage{
		{dashPageGeneral, "General"},
		{dashPageAgents, "Agents"},
		{dashPageNotifications, "Notifications"},
		{dashPageComputerUse, "Computer use"},
		{dashPageMobile, "Mobile"},
		{dashPageMore, "More"},
	}...)
	for _, p := range projects {
		pages = append(pages, dashSettingsPage{dashPageProject + p.ID, dashProjectName(p)})
	}
	return pages
}

func (m dashModel) settingsPageIndex() int {
	for i, p := range m.settingsPages() {
		if p.id == m.settings.page {
			return i
		}
	}
	return 0
}

func (m dashModel) openSettings(page string, nav bool) (tea.Model, tea.Cmd) {
	m.mode = modeSettings
	m.flash = ""
	m.settings.nav = nav
	return m.showSettingsPage(page)
}

func (m dashModel) showSettingsPage(page string) (tea.Model, tea.Cmd) {
	m.settings.page = page
	m.settings.cursor = 0
	m.settings.edit = editNone
	m.settings.rows = nil
	m.settings.err = nil
	m.settings.loaded = false
	m.settings.wantID = ""
	cmd := m.loadSettings()
	return m, cmd
}

func (m *dashModel) loadSettings() tea.Cmd {
	m.settings.seq++
	if m.settings.page == dashPageMore {
		m.settings.rows, m.settings.loaded = dashMoreSettings(), true
		return nil
	}
	backend, ctx, page, seq := m.backend, m.ctx, m.settings.page, m.settings.seq
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, dashFetchTimeout)
		defer cancel()
		rows, err := backend.Settings(ctx, page)
		return dashSettingsMsg{seq: seq, rows: rows, err: err}
	}
}

func (m dashModel) applySettings(msg dashSettingsMsg) (tea.Model, tea.Cmd) {
	if msg.seq != m.settings.seq {
		return m, nil
	}
	m.settings.loaded = true
	m.settings.err = msg.err
	if msg.err != nil {
		return m, nil
	}
	m.settings.rows = msg.rows
	m.settings.cursor = clampInt(m.settings.cursor, 0, max(len(m.settingsRows())-1, 0))
	if id := m.settings.wantID; id != "" {
		m.settings.wantID = ""
		for _, row := range m.settingsRows() {
			if row.id == id && row.value != m.settings.wantValue {
				m.setFlash(row.label+" was saved, but its current value is "+dashSettingValue(row), true)
			}
		}
	}
	return m, nil
}

// localSettings are the rows dash keeps itself, shown first on General.
func (m dashModel) localSettings() []dashSetting {
	return []dashSetting{
		{id: dashSettingTheme, section: "Appearance", label: "Color theme", kind: settingChoice, value: m.prefs.Theme, options: dashThemeOptions(),
			hint: "The desktop app's themes. This dashboard keeps its own choice."},
		{id: dashSettingAppearance, section: "Appearance", label: "Theme", kind: settingChoice, value: m.prefs.Appearance,
			options: []dashOption{{dashAppearanceSystem, "System"}, {dashAppearanceLight, "Light"}, {dashAppearanceDark, "Dark"}},
			hint:    "System follows your terminal's background. The Terminal color theme always does."},
		{id: dashSettingOpenOrchestrator, section: "Navigation", label: "Open orchestrator with enter", kind: settingToggle, value: dashOnOff(m.prefs.OpenOrchestrator),
			hint: "Enter on a project opens its orchestrator's chat instead of its sessions."},
		{id: dashSettingBoard, section: "Navigation", label: "Show sessions as a board", kind: settingToggle, value: dashOnOff(m.prefs.Board),
			hint: "The desktop app's board instead of the list. b switches too."},
		{id: dashSettingChatMouse, section: "Navigation", label: "Mouse in chat", kind: settingToggle, value: dashOnOff(m.prefs.ChatMouse),
			hint: "Scroll with the wheel or trackpad and click the scroll buttons. Off leaves the mouse to your terminal, for selecting text."},
		{id: dashSettingSaveResources, section: "Resources", label: "Save resources", kind: settingChoice, value: m.prefs.SaveResources,
			options: []dashOption{{dashSaveWhileWorking, "While agents work"}, {dashSaveAlways, "Always"}, {dashSaveNever, "Never"}},
			hint:    "Refreshes this dashboard less often, and rarely while its terminal is in the background, so agents get the CPU."},
		{id: dashSettingSleepIdleChats, section: "Resources", label: "Sleep idle chat agents", kind: settingToggle, value: dashOnOff(m.prefs.SleepIdleChats),
			hint: "Stops the agent process of a worker chat that sits idle, to free memory. It starts again with your next message."},
	}
}

func dashMoreSettings() []dashSetting {
	command := func(label, command string) dashSetting {
		return dashSetting{id: label, section: "In the terminal", label: label, kind: settingInfo, value: command, hint: "Run it in a shell."}
	}
	desktop := func(label, hint string) dashSetting {
		return dashSetting{id: label, section: "Only in the desktop app", label: label, kind: settingInfo, value: "Desktop app", hint: hint}
	}
	return []dashSetting{
		command("Connectors", "ao connector"),
		command("Agent accounts", "ao account"),
		command("Browser in Chrome", "ao browser chrome setup"),
		command("Remote hosts", "ao hosts"),
		command("Updates", "ao update"),
		command("Report a problem", "ao triage"),
		desktop("Language", "The dashboard is in English."),
		desktop("Window and navigation", "Project avatars, translucency, pointer cursor, gestures, default editor and terminal shell."),
		desktop("Chat composer", "Send key and follow-up behavior."),
		desktop("Sounds and banners", "Desktop notifications and their types."),
		desktop("Browser profiles", "Profiles, passwords, imports and downloads."),
		desktop("Privacy", "Analytics and telemetry choices."),
		desktop("Mobile pairing", "The pairing code and the list of paired devices."),
		desktop("Cloud, teams and billing", "Everything that needs an Orchestrator Cloud sign-in."),
	}
}

func (m dashModel) settingsRows() []dashSetting {
	if m.settings.page != dashPageGeneral {
		return m.settings.rows
	}
	return append(m.localSettings(), m.settings.rows...)
}

func (m dashModel) currentSetting() (dashSetting, bool) {
	rows := m.settingsRows()
	if m.settings.cursor < 0 || m.settings.cursor >= len(rows) {
		return dashSetting{}, false
	}
	return rows[m.settings.cursor], true
}

func (m dashModel) handleSettingsKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch m.settings.edit {
	case editPick:
		return m.handlePickKey(msg.String())
	case editText, editLines:
		return m.handleSettingInputKey(msg)
	case editConfirm:
		m.settings.edit = editNone
		row, ok := m.currentSetting()
		if name := msg.String(); ok && (name == "y" || name == "Y") {
			return m.saveSetting(row, dashOn)
		}
		m.setFlash("Nothing was changed", false)
		return m, nil
	}
	m.flash = ""
	step := 0
	switch msg.String() {
	case "esc", "q", "s":
		m.mode = modeBrowse
		return m, nil
	case "tab", "shift+tab":
		m.settings.nav = !m.settings.nav
	case "h", "left":
		m.settings.nav = true
	case "l", "right":
		m.settings.nav = false
	case "j", "down":
		step = 1
	case "k", "up":
		step = -1
	case "g", "home":
		step = -1 << 20
	case "G", "end":
		step = 1 << 20
	case "[", "]":
		if msg.String() == "[" {
			return m.stepSettingsPage(-1)
		}
		return m.stepSettingsPage(1)
	case "r":
		cmd := m.loadSettings()
		return m, cmd
	case "enter", "space":
		if m.settings.nav {
			m.settings.nav = false
			return m, nil
		}
		return m.activateSetting()
	}
	if step == 0 {
		return m, nil
	}
	if m.settings.nav {
		return m.stepSettingsPage(step)
	}
	m.settings.cursor = clampInt(m.settings.cursor+step, 0, max(len(m.settingsRows())-1, 0))
	return m, nil
}

func (m dashModel) stepSettingsPage(step int) (tea.Model, tea.Cmd) {
	pages := m.settingsPages()
	at := m.settingsPageIndex()
	next := clampInt(at+step, 0, len(pages)-1)
	if next == at {
		return m, nil
	}
	return m.showSettingsPage(pages[next].id)
}

func (m dashModel) activateSetting() (tea.Model, tea.Cmd) {
	row, ok := m.currentSetting()
	if !ok || row.kind == settingInfo {
		return m, nil
	}
	if m.settings.saving {
		m.setFlash("Wait for the last change to be saved", true)
		return m, nil
	}
	m.settings.problem = ""
	switch row.kind {
	case settingToggle:
		if row.value == dashOn {
			return m.saveSetting(row, dashOff)
		}
		if row.confirm != "" {
			m.settings.edit = editConfirm
			return m, nil
		}
		return m.saveSetting(row, dashOn)
	case settingChoice:
		m.settings.edit = editPick
		m.settings.pick = 0
		for i, o := range row.options {
			if o.value == row.value {
				m.settings.pick = i
			}
		}
	case settingText:
		m.settings.input.SetValue(row.value)
		if m.settings.input.Value() != row.value {
			return m.refuseSettingEdit()
		}
		m.settings.edit = editText
		m.settings.input.CursorEnd()
		cmd := m.settings.input.Focus()
		return m, cmd
	case settingLines:
		m.settings.area.SetHeight(max(m.bodyHeight()-6, 3))
		m.settings.area.SetValue(row.value)
		if m.settings.area.Value() != row.value {
			return m.refuseSettingEdit()
		}
		m.settings.edit = editLines
		cmd := m.settings.area.Focus()
		return m, cmd
	}
	return m, nil
}

// refuseSettingEdit keeps a value this editor would alter, such as one with tabs.
func (m dashModel) refuseSettingEdit() (tea.Model, tea.Cmd) {
	m.setFlash("This value has characters the dashboard cannot keep; edit it in the desktop app", true)
	return m, nil
}

func (m dashModel) handlePickKey(keyName string) (tea.Model, tea.Cmd) {
	row, ok := m.currentSetting()
	if !ok {
		m.settings.edit = editNone
		return m, nil
	}
	move := func(to int) {
		m.settings.pick = clampInt(to, 0, len(row.options)-1)
		m.previewSetting(row.id, row.options[m.settings.pick].value)
	}
	switch keyName {
	case "j", "down":
		move(m.settings.pick + 1)
	case "k", "up":
		move(m.settings.pick - 1)
	case "g", "home":
		move(0)
	case "G", "end":
		move(len(row.options) - 1)
	case "esc", "q":
		m.settings.edit = editNone
		m.applyTheme()
	case "enter", "space":
		m.settings.edit = editNone
		return m.saveSetting(row, row.options[m.settings.pick].value)
	}
	return m, nil
}

// previewSetting shows a theme while it is highlighted, before it is chosen.
func (m *dashModel) previewSetting(id, value string) {
	saved := m.prefs
	switch id {
	case dashSettingTheme:
		m.prefs.Theme = value
	case dashSettingAppearance:
		m.prefs.Appearance = value
	default:
		return
	}
	m.applyTheme()
	m.prefs = saved
}

func (m dashModel) handleSettingInputKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	row, ok := m.currentSetting()
	keyName := msg.String()
	lines := m.settings.edit == editLines
	if keyName == "esc" || !ok {
		m.closeSettingInput()
		return m, nil
	}
	if (keyName == "enter" && !lines) || (keyName == "ctrl+s" && lines) {
		value := m.settings.input.Value()
		if lines {
			value = m.settings.area.Value()
		}
		if value == row.value {
			m.closeSettingInput()
			return m, nil
		}
		return m.saveSetting(row, value)
	}
	if keyName == "enter" {
		m.settings.area.InsertString("\n")
		return m, nil
	}
	var cmd tea.Cmd
	if lines {
		m.settings.area, cmd = m.settings.area.Update(msg)
	} else {
		m.settings.input, cmd = m.settings.input.Update(msg)
	}
	return m, cmd
}

func (m *dashModel) closeSettingInput() {
	m.settings.edit = editNone
	m.settings.problem = ""
	m.settings.input.Blur()
	m.settings.area.Blur()
}

func (m dashModel) saveSetting(row dashSetting, value string) (tea.Model, tea.Cmd) {
	switch row.id {
	case dashSettingTheme:
		m.prefs.Theme = value
	case dashSettingAppearance:
		m.prefs.Appearance = value
	case dashSettingOpenOrchestrator:
		m.prefs.OpenOrchestrator = value == dashOn
	case dashSettingBoard:
		m.prefs.Board = value == dashOn
		m.ensureSelection()
	case dashSettingChatMouse:
		m.prefs.ChatMouse = value == dashOn
	case dashSettingSaveResources:
		m.prefs.SaveResources = value
	case dashSettingSleepIdleChats:
		backend := m.backend
		row.save = func(ctx context.Context, value string) error { return backend.SleepIdleChats(ctx, value == dashOn) }
	}
	if row.save == nil {
		m.applyTheme()
		m.savePrefs()
		return m, nil
	}
	if value == row.value || m.settings.saving {
		return m, nil
	}
	if m.daemonDown {
		m.setFlash("The daemon is not reachable", true)
		return m, nil
	}
	m.settings.saving = true
	m.settings.problem = ""
	ctx, page := m.ctx, m.settings.page
	return m, func() tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, commandTimeout)
		defer cancel()
		return dashSettingSavedMsg{page: page, id: row.id, label: row.label, value: value, err: row.save(ctx, value)}
	}
}

func (m dashModel) applySettingSaved(msg dashSettingSavedMsg) (tea.Model, tea.Cmd) {
	m.settings.saving = false
	if msg.err != nil {
		m.settings.problem = msg.err.Error()
		m.setFlash("Could not save "+msg.label+": "+msg.err.Error(), true)
		return m, nil
	}
	if msg.page == m.settings.page {
		m.closeSettingInput()
	}
	m.setFlash("Saved "+msg.label, false)
	if msg.id == dashSettingSleepIdleChats {
		m.prefs.SleepIdleChats = msg.value == dashOn
		m.savePrefs()
		return m, nil
	}
	var refresh, load tea.Cmd
	if strings.HasPrefix(msg.page, dashPageProject) {
		refresh = m.startRefresh()
	}
	if m.mode == modeSettings && msg.page == m.settings.page {
		m.settings.wantID, m.settings.wantValue = msg.id, msg.value
		load = m.loadSettings()
	}
	return m, tea.Batch(refresh, load)
}

func dashSettingValue(row dashSetting) string {
	if row.summary != "" {
		return row.summary
	}
	switch row.kind {
	case settingToggle:
		return dashSentence(row.value)
	case settingChoice:
		for _, o := range row.options {
			if o.value == row.value {
				return o.label
			}
		}
	}
	return emptyDash(dashClean(row.value))
}

func (m dashModel) renderSettingsNav(w, h int) []string {
	lines := []string{dashMuted.Render("Settings")}
	at := 0
	for i, p := range m.settingsPages() {
		if i > 0 && strings.HasPrefix(p.id, dashPageProject) && !strings.HasPrefix(m.settingsPages()[i-1].id, dashPageProject) {
			lines = append(lines, "", dashMuted.Render("Projects"))
		}
		cursor, style := " ", dashPlain
		if p.id == m.settings.page {
			cursor, at = "›", len(lines)
			style = dashBold
			if m.settings.nav {
				style = style.Background(dashColorSelected)
			}
		}
		lines = append(lines, style.Render(fitText(cursor+" "+p.label, w)))
	}
	return clipLines(lines, h, at)
}

func (m dashModel) renderSettings(w, h int) []string {
	pages := m.settingsPages()
	title := pages[m.settingsPageIndex()].label
	head := []string{dashBold.Render(fitText("Settings · "+title, w)), ""}
	row, ok := m.currentSetting()
	switch {
	case m.settings.edit == editPick && ok:
		return append(head, m.renderSettingPicker(row, w, h-len(head))...)
	case (m.settings.edit == editText || m.settings.edit == editLines) && ok:
		view := []string{"  " + m.settings.input.View()}
		if m.settings.edit == editLines {
			view = strings.Split(m.settings.area.View(), "\n")
		}
		out := slices.Concat(head, []string{dashBold.Render(row.label)}, view)
		if m.settings.problem != "" {
			return append(out, "", lipgloss.NewStyle().Foreground(dashColorFailure).Render(fitText(dashClean(m.settings.problem), w)))
		}
		return append(out, dashHint(row.hint, w)...)
	case m.settings.edit == editConfirm && ok:
		out := slices.Concat(head, []string{dashBold.Render(fitText("Turn on "+row.label+"?", w)), ""}, dashWrapBlock(row.confirm, w, ""))
		return append(out, "", "Press y to turn it on, any other key to cancel.")
	}

	valueW := clampInt(w/3, 12, 40)
	labelW := max(w-valueW-3, 8)
	var body []string
	at := 0
	section := ""
	for i, s := range m.settingsRows() {
		if s.section != section {
			section = s.section
			if len(body) > 0 {
				body = append(body, "")
			}
			body = append(body, dashMuted.Render(section))
		}
		cursor, labelStyle, valueStyle := " ", dashPlain, dashPlain
		switch {
		case s.kind == settingInfo:
			valueStyle = dashMuted
		case s.kind == settingToggle && s.value == dashOn:
			valueStyle = lipgloss.NewStyle().Foreground(dashColorReady)
		case s.kind == settingToggle:
			valueStyle = dashMuted
		}
		if i == m.settings.cursor && !m.settings.nav {
			cursor, at = "›", len(body)
			labelStyle = dashBold.Background(dashColorSelected)
			valueStyle = valueStyle.Background(dashColorSelected)
		}
		body = append(body, labelStyle.Render(cursor+" "+fitText(s.label, labelW)+" ")+valueStyle.Render(fitText(dashSettingValue(s), valueW)))
	}
	switch {
	case m.settings.err != nil && errors.Is(m.settings.err, errDaemonUnavailable):
		body = append(body, "", dashMuted.Render("The other settings need the daemon."))
	case m.settings.err != nil:
		body = append(body, "")
		for _, line := range dashWrapBlock("Could not read settings: "+dashClean(m.settings.err.Error()), w, "") {
			body = append(body, lipgloss.NewStyle().Foreground(dashColorFailure).Render(line))
		}
	case !m.settings.loaded:
		body = append(body, "", dashMuted.Render("Loading…"))
	}

	bodyH := max(h-len(head)-dashSettingsFooterLines, 1)
	out := slices.Concat(head, clipLines(body, bodyH, at))
	for len(out) < len(head)+bodyH {
		out = append(out, "")
	}
	if ok && !m.settings.nav {
		out = append(out, dashHint(row.hint, w)...)
	}
	return out
}

func dashHint(hint string, w int) []string {
	out := []string{""}
	if hint == "" {
		return out
	}
	for _, line := range strings.Split(ansi.Wrap(hint, max(w, 1), ""), "\n") {
		out = append(out, dashMuted.Render(line))
	}
	return out[:min(len(out), dashSettingsFooterLines)]
}

func (m dashModel) renderSettingPicker(row dashSetting, w, h int) []string {
	options := make([]string, 0, len(row.options))
	for i, o := range row.options {
		cursor, style, mark := " ", dashPlain, " "
		if o.value == row.value {
			mark = "•"
		}
		if i == m.settings.pick {
			cursor = "›"
			style = dashBold.Background(dashColorSelected)
		}
		options = append(options, style.Render(fitText(fmt.Sprintf("%s %s %s", cursor, mark, o.label), min(w, 48))))
	}
	return append([]string{dashBold.Render(fitText(row.label, w))}, clipLines(options, max(h-1, 1), m.settings.pick)...)
}
