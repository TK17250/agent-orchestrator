package cli

import (
	"context"
	"errors"
	"fmt"
	"image/color"
	"reflect"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textarea"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
)

// dashPane is the pane that owns j/k navigation.
type dashPane int

const (
	paneProjects dashPane = iota
	paneSessions
)

// dashMode is the interaction layer on top of browsing.
type dashMode int

const (
	modeBrowse dashMode = iota
	modeFilter
	modeSend
	modeKill
	modeSpawn
	modeHelp
	modeQuit
	modeAddProject
	modeNewChat
	modeChat
	modeSettings
	modeGit
	modeOrchestrator
	modeDiff
	modeArchive
	modeInbox
)

const (
	// dashPollLive is the safety-net refresh while the change stream is up.
	dashPollLive = 30 * time.Second
	// dashPollOffline is the refresh cadence while the stream is down or the
	// daemon is unreachable, so the board reconnects on its own.
	dashPollOffline = 3 * time.Second
	// dashDebounce coalesces a burst of change events into one refresh.
	dashDebounce     = 250 * time.Millisecond
	dashFetchTimeout = 15 * time.Second
	// While saving resources, change-driven refreshes keep this distance.
	dashSaveGap           = 3 * time.Second
	dashSaveGapChat       = 10 * time.Second
	dashSaveGapBackground = 15 * time.Second
	dashTickEvery         = time.Second
	// dashTickFloor keeps a read that stays due from spinning.
	dashTickFloor = 250 * time.Millisecond
)

type (
	dashSnapshotMsg struct {
		snap dashSnapshot
		err  error
	}
	dashDetailMsg struct {
		detail dashDetail
		err    error
	}
	dashStreamMsg  dashStreamEvent
	dashTickMsg    time.Time
	dashRefreshMsg struct{}
	dashActionMsg  struct {
		text string
		err  error
		// selectID moves the selection to a newly created session.
		selectID string
	}
	dashQuitPlanMsg struct {
		plan dashQuitPlan
		err  error
	}
	// dashSignalMsg asks the dashboard to quit because of a signal (SIGTERM,
	// SIGHUP when the terminal closes): there is no one left to ask.
	dashSignalMsg struct{}
	// dashNoticeMsg reports a background failure in the footer.
	dashNoticeMsg struct{ text string }
)

type dashModel struct {
	ctx     context.Context
	backend dashBackend
	scope   string
	stream  <-chan dashStreamEvent
	now     func() time.Time

	width, height int

	snap      dashSnapshot
	loaded    bool
	lastFetch time.Time
	// fetchErr is the last refresh failure that is not a missing daemon.
	fetchErr   error
	daemonDown bool
	live       bool

	refreshing       bool
	refreshQueued    bool
	refreshScheduled bool

	focus         dashPane
	projectCursor int // 0 is "All projects"; i is projects()[i-1]
	// sidebarSession is the worker row under the sidebar cursor, "" on a project.
	sidebarSession string
	selectedID     string

	detailOpen    bool
	detail        dashDetail
	detailLoading bool

	mode        dashMode
	filter      textinput.Model
	compose     textarea.Model
	spawnName   textinput.Model
	spawnPrompt textarea.Model
	spawnField  int
	spawnTarget string
	killTarget  string

	// Add project: the source picker, its fields, and a pending git-init
	// question for a folder that is not a repository yet.
	addSource      dashProjectSource
	addField       int
	addPath        textinput.Model
	addURL         textinput.Model
	addConfirmInit bool
	addProblem     string
	// pendingProjectID moves the sidebar to a project once a refresh lists it.
	pendingProjectID string

	// New chat: target project ("" for standalone), agent, first message.
	newChatTarget  string
	newChatField   int
	newChatAgent   textinput.Model
	newChatMessage textarea.Model

	// Chat view for one session.
	chat          dashConversation
	chatLoaded    bool
	chatErr       error
	chatFetching  bool
	chatQueued    bool
	chatLastFetch time.Time
	chatCompose   textarea.Model
	chatSending   bool
	chatPending   string
	// chatTop is the message the transcript is held at while scrolled up, nil
	// when it follows the newest one.
	chatTop *dashChatAnchor
	// chatSeen is the newest message when the transcript was scrolled up.
	chatSeen int64
	// chatSendErr is why the last message was not sent.
	chatSendErr error

	// chatFromSidebar returns to the sidebar when the chat closes.
	chatFromSidebar bool
	// chatFromOverview returns to the orchestrator view when the chat closes.
	chatFromOverview bool
	// chatStale is set when the open chat changed since it was last read.
	chatStale bool
	// term is the open turn of a terminal session in the chat view.
	term dashLive
	// chatDrafts keeps unsent text per session while another chat is open.
	chatDrafts map[string]string

	// chatReturn is the view the chat was opened from.
	chatReturn dashMode
	answer     dashAnswerView

	diff      dashDiffView
	archive   dashArchiveView
	inbox     dashInboxView
	spawnPick dashSpawnChoice

	settings  dashSettingsState
	git       dashGitView
	orch      dashOrchView
	prefs     dashPrefs
	prefsPath string

	// termLight is the terminal's own background; canvasReady holds the theme's
	// background back until the terminal has reported it.
	termLight          bool
	canvasReady        bool
	canvasBG, canvasFG color.Color

	frame      *dashFrame
	transcript *dashTranscript
	// lists belongs to snap: every new snapshot starts an empty one.
	lists *dashListing

	// wakeAt is when the next tick is due; zero until the first one arrived.
	wakeAt time.Time

	// blurred reports that the terminal lost focus, where it says so.
	blurred bool
	// refreshForeign is set while every pending change is for a session other
	// than the open chat's.
	refreshForeign bool

	busy     string
	flash    string
	flashErr bool

	// planQuit, when set, is asked whether quitting needs a confirmation
	// because this exit would stop a daemon with sessions mid-turn.
	planQuit func(context.Context) (dashQuitPlan, error)
	quitPlan dashQuitPlan
	// exitChoice is read by the command after the program ends.
	exitChoice dashExitChoice
}

func newDashModel(ctx context.Context, backend dashBackend, scope string, stream <-chan dashStreamEvent, now func() time.Time) dashModel {
	filter := textinput.New()
	filter.Prompt = "/"
	filter.Placeholder = "filter sessions"

	compose := newDashTextarea("Write a message")

	name := textinput.New()
	name.Prompt = ""
	name.Placeholder = "A few words"
	name.CharLimit = maxDisplayNameLen

	m := dashModel{
		ctx:         ctx,
		backend:     backend,
		scope:       scope,
		stream:      stream,
		now:         now,
		width:       100,
		height:      30,
		focus:       paneSessions,
		filter:      filter,
		compose:     compose,
		spawnName:   name,
		spawnPrompt: newDashTextarea("What should the worker do?"),

		addPath:        newDashInput(projectSourceNew.pathPlaceholder()),
		addURL:         newDashInput("https://github.com/owner/repo.git"),
		newChatAgent:   newDashInput("Project default"),
		newChatMessage: newDashTextarea("What do you want to work on?"),
		chatCompose:    newDashTextarea("Message the agent"),

		frame:      &dashFrame{},
		transcript: &dashTranscript{},
		lists:      &dashListing{},
		answer:     dashAnswerView{input: newDashInput("Your answer")},

		settings: newDashSettingsState(),
		prefs:    defaultDashPrefs(),
	}
	m.applyTheme()
	m.chatCompose.SetHeight(dashChatComposeHeight)
	m.layoutInputs()
	return m
}

func newDashTextarea(placeholder string) textarea.Model {
	ta := textarea.New()
	ta.ShowLineNumbers = false
	ta.Prompt = "  "
	ta.Placeholder = placeholder
	ta.SetHeight(4)
	// Enter submits; a newline needs ctrl+j (or shift+enter where the terminal
	// reports it), matching chat composers.
	ta.KeyMap.InsertNewline = key.NewBinding(key.WithKeys("ctrl+j", "shift+enter"))
	return ta
}

func (m dashModel) Init() tea.Cmd {
	cmds := []tea.Cmd{dashTickIn(dashTickEvery), m.waitStream(), tea.RequestBackgroundColor, m.sleepIdleChats()}
	if !m.loaded {
		cmds = append(cmds, m.fetchSnapshot())
	}
	return tea.Batch(cmds...)
}

// sleepIdleChats turns the daemon's idle-chat sleep on again, since a daemon
// forgets it when it restarts.
func (m dashModel) sleepIdleChats() tea.Cmd {
	if !m.prefs.SleepIdleChats {
		return nil
	}
	backend, ctx := m.backend, m.ctx
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, dashFetchTimeout)
		defer cancel()
		if err := backend.SleepIdleChats(ctx, true); err != nil {
			return dashNoticeMsg{text: "Could not turn on sleep for idle chats: " + err.Error()}
		}
		return nil
	}
}

// saving reports whether the dashboard should hold back for working agents.
func (m dashModel) saving() bool {
	switch m.prefs.SaveResources {
	case dashSaveAlways:
		return true
	case dashSaveNever:
		return false
	}
	return slices.ContainsFunc(m.snap.Sessions, func(s dashSession) bool { return s.Activity.State == "active" })
}

// refreshDelay is how long a change waits before the board is read again.
func (m dashModel) refreshDelay() time.Duration {
	if !m.saving() {
		return dashDebounce
	}
	gap := dashSaveGap
	switch {
	case m.blurred:
		gap = dashSaveGapBackground
	case m.mode == modeChat:
		gap = dashSaveGapChat
	}
	return max(gap-m.now().Sub(m.lastFetch), dashDebounce)
}

func dashTickIn(d time.Duration) tea.Cmd {
	return tea.Tick(d, func(t time.Time) tea.Msg { return dashTickMsg(t) })
}

// nextWake is when the dashboard next has something to do without being told.
func (m dashModel) nextWake() time.Time {
	// What is being read now wakes the dashboard itself when it arrives.
	at := m.now().Add(dashPollLive)
	sooner := func(t time.Time) {
		if t.Before(at) {
			at = t
		}
	}
	if !m.blurred {
		sooner(m.now().Add(dashFrameMaxAge))
	}
	if !m.refreshing {
		sooner(m.refreshAt())
	}
	if m.mode == modeChat && !m.chatFetching {
		sooner(m.chatPollAt())
	}
	if m.mode == modeGit && !m.git.fetching {
		sooner(m.gitPollAt())
	}
	if m.mode == modeOrchestrator && !m.orch.fetching {
		sooner(m.overviewAt())
	}
	if m.term.stop != nil {
		sooner(m.now().Add(dashTickEvery))
	}
	return at
}

// syncTick sleeps until the next wake-up, so an idle dashboard uses no CPU. A
// tick that a sooner one replaced still arrives, and finds nothing due.
func (m *dashModel) syncTick() tea.Cmd {
	if m.wakeAt.IsZero() {
		return nil
	}
	now, at := m.now(), m.nextWake()
	if m.wakeAt.After(now) && !at.Before(m.wakeAt) {
		return nil
	}
	wait := max(at.Sub(now), dashTickFloor)
	m.wakeAt = now.Add(wait)
	return dashTickIn(wait)
}

func (m dashModel) refreshAt() time.Time {
	interval := dashPollLive
	if !m.live || m.daemonDown {
		interval = dashPollOffline
	}
	return m.lastFetch.Add(interval)
}

func (m dashModel) waitStream() tea.Cmd {
	if m.stream == nil {
		return nil
	}
	ch := m.stream
	return func() tea.Msg {
		ev, ok := <-ch
		if !ok {
			return nil
		}
		return dashStreamMsg(ev)
	}
}

func (m dashModel) fetchSnapshot() tea.Cmd {
	backend, ctx, scope := m.backend, m.ctx, m.scope
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, dashFetchTimeout)
		defer cancel()
		snap, err := backend.Snapshot(ctx, scope)
		return dashSnapshotMsg{snap: snap, err: err}
	}
}

func (m dashModel) fetchDetail(sess dashSession) tea.Cmd {
	backend, ctx := m.backend, m.ctx
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, dashFetchTimeout)
		defer cancel()
		detail, err := backend.Detail(ctx, sess)
		return dashDetailMsg{detail: detail, err: err}
	}
}

// startRefresh begins a snapshot fetch, or queues one behind a fetch already
// in flight so a change during the fetch is never lost.
func (m *dashModel) startRefresh() tea.Cmd {
	if m.refreshing {
		m.refreshQueued = true
		return nil
	}
	m.refreshing = true
	m.lastFetch = m.now()
	return m.fetchSnapshot()
}

// keepsFrame reports whether msg leaves the screen as it is.
func (m dashModel) keepsFrame(msg tea.Msg) bool {
	switch msg := msg.(type) {
	case dashStreamMsg:
		return msg.Connected == m.live
	case dashTickMsg:
		return m.canvasReady
	case dashRefreshMsg, dashLiveMsg:
		return true
	case dashSnapshotMsg:
		return msg.err == nil && m.loaded && !m.daemonDown && m.fetchErr == nil && !m.detailOpen &&
			m.pendingProjectID == "" && reflect.DeepEqual(msg.snap, m.snap)
	case dashChatMsg:
		return msg.err == nil && m.chatErr == nil && m.chatLoaded && m.chatPending == "" && reflect.DeepEqual(m.keepRead(msg.conv), m.chat)
	case dashOverviewMsg:
		return m.sameOverview(msg)
	case tea.MouseReleaseMsg, tea.MouseMotionMsg:
		return true
	}
	return false
}

func (m dashModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	next, cmd := m.update(msg)
	model, ok := next.(dashModel)
	if !ok {
		return next, cmd
	}
	model.syncAnswer()
	liveCmd := model.syncLive()
	tickCmd := model.syncTick()
	return model, tea.Batch(cmd, liveCmd, tickCmd)
}

func (m dashModel) update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if !m.keepsFrame(msg) {
		m.frame.valid = false
	}
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.layoutInputs()
		m.layoutPatch()
		return m, nil
	case dashSnapshotMsg:
		return m.applySnapshot(msg)
	case dashDetailMsg:
		if msg.err != nil {
			m.detailLoading = false
			m.setFlash(msg.err.Error(), true)
			return m, nil
		}
		if msg.detail.SessionID == m.selectedID {
			m.detail = msg.detail
			m.detailLoading = false
		}
		return m, nil
	case dashStreamMsg:
		m.live = msg.Connected
		var cmd tea.Cmd
		change := dashStreamEvent(msg)
		foreign := msg.Changed && !change.concerns(m.chat.SessionID)
		if msg.Changed && !foreign {
			m.chatStale = true
		}
		if msg.Changed && m.refreshScheduled {
			m.refreshForeign = m.refreshForeign && foreign
		}
		if msg.Changed && !m.refreshScheduled {
			m.refreshScheduled = true
			m.refreshForeign = foreign
			cmd = tea.Tick(m.refreshDelay(), func(time.Time) tea.Msg { return dashRefreshMsg{} })
		}
		var gitCmd tea.Cmd
		if msg.Changed && m.mode == modeGit && !m.git.scheduled && change.concerns(m.git.state.SessionID) {
			m.git.scheduled = true
			gitCmd = tea.Tick(dashGitCoalesce, func(time.Time) tea.Msg { return dashGitRefreshMsg{} })
		}
		m.orch.stale = m.orch.stale || msg.Changed
		return m, tea.Batch(cmd, gitCmd, m.waitStream())
	case dashGitRefreshMsg:
		m.git.scheduled = false
		cmd := m.fetchGit()
		return m, cmd
	case dashRefreshMsg:
		m.refreshScheduled = false
		cmd := m.startRefresh()
		var chatCmd tea.Cmd
		if !m.refreshForeign {
			chatCmd = m.startChatFetch()
		}
		m.refreshForeign = false
		return m, tea.Batch(cmd, chatCmd)
	case dashTickMsg:
		m.canvasReady = true
		if m.wakeAt.IsZero() {
			m.wakeAt = m.now()
		}
		var cmd, chatCmd tea.Cmd
		if !m.now().Before(m.refreshAt()) {
			cmd = m.startRefresh()
		}
		if m.chatPollDue() {
			chatCmd = m.startChatFetch()
		}
		if m.mode != modeGit {
			m.stopGitWatch()
		}
		var gitCmd tea.Cmd
		if m.gitPollDue() {
			gitCmd = m.fetchGit()
		}
		var overviewCmd tea.Cmd
		if m.overviewDue() {
			overviewCmd = m.fetchOverview()
		}
		return m, tea.Batch(cmd, chatCmd, gitCmd, overviewCmd)
	case dashActionMsg:
		m.busy = ""
		if msg.err != nil {
			m.setFlash(msg.err.Error(), true)
		} else {
			m.setFlash(msg.text, false)
		}
		// A failed start still leaves a session behind; select it too.
		if msg.selectID != "" {
			m.selectedID = msg.selectID
		}
		cmd := m.startRefresh()
		return m, cmd
	case dashQuitPlanMsg:
		m.busy = ""
		if msg.err == nil && msg.plan.NeedsConfirm {
			m.mode = modeQuit
			m.quitPlan = msg.plan
			return m, nil
		}
		// Without a plan the command decides on exit and keeps a daemon that
		// has sessions mid-turn, so quitting here is always safe.
		m.exitChoice = exitAutomatic
		return m, tea.Quit
	case dashSignalMsg:
		m.exitChoice = exitAutomatic
		return m, tea.Quit
	case dashProjectAddedMsg:
		return m.applyProjectAdded(msg)
	case dashChatStartedMsg:
		return m.applyChatStarted(msg)
	case dashChatMsg:
		return m.applyChat(msg)
	case dashChatSentMsg:
		return m.applyChatSent(msg)
	case dashOverviewMsg:
		return m.applyOverview(msg)
	case dashAnsweredMsg:
		return m.applyAnswered(msg)
	case dashChangesMsg:
		return m.applyChanges(msg)
	case dashPatchMsg:
		return m.applyPatch(msg)
	case dashArchiveMsg:
		return m.applyArchive(msg)
	case dashArchiveDoneMsg:
		return m.applyArchiveDone(msg)
	case dashInboxMsg:
		return m.applyInbox(msg)
	case dashInboxDoneMsg:
		return m.applyInboxDone(msg)
	case dashAgentsMsg:
		return m.applyAgents(msg), nil
	case dashModelsMsg:
		return m.applyModels(msg), nil
	case dashLiveMsg:
		return m.applyLive(msg), nil
	case tea.MouseWheelMsg:
		return m.handleWheel(msg), nil
	case tea.MouseClickMsg:
		return m.handleClick(msg), nil
	case tea.MouseReleaseMsg, tea.MouseMotionMsg:
		return m, nil
	case dashGitMsg:
		return m.applyGit(msg)
	case dashGitWatchEndedMsg:
		if msg.sessionID == m.git.state.SessionID {
			m.git.stopWatch = nil
		}
		return m, nil
	case dashGitDoneMsg:
		return m.applyGitDone(msg)
	case dashSettingsMsg:
		return m.applySettings(msg)
	case dashSettingSavedMsg:
		return m.applySettingSaved(msg)
	case dashNoticeMsg:
		m.setFlash(msg.text, true)
		return m, nil
	case tea.BackgroundColorMsg:
		// Once the theme's background is painted the terminal reports that one.
		if !m.canvasReady {
			m.termLight = !msg.IsDark()
			m.canvasReady = true
			m.applyTheme()
		}
		return m, nil
	case tea.BlurMsg:
		m.blurred = true
		return m, nil
	case tea.FocusMsg:
		if !m.blurred {
			return m, nil
		}
		m.blurred = false
		cmd := m.startRefresh()
		chatCmd := m.startChatFetch()
		return m, tea.Batch(cmd, chatCmd)
	case tea.KeyPressMsg:
		return m.handleKey(msg)
	}
	return m.updateInputs(msg)
}

func (m dashModel) applySnapshot(msg dashSnapshotMsg) (dashModel, tea.Cmd) {
	m.refreshing = false
	var cmds []tea.Cmd
	if m.refreshQueued {
		m.refreshQueued = false
		cmds = append(cmds, m.startRefresh())
	}
	if msg.err != nil {
		if errors.Is(msg.err, errDaemonUnavailable) {
			m.daemonDown = true
			m.live = false
		} else {
			m.fetchErr = msg.err
		}
		return m, tea.Batch(cmds...)
	}
	if m.daemonDown {
		cmds = append(cmds, m.sleepIdleChats())
	}
	m.daemonDown = false
	m.fetchErr = nil
	m.loaded = true
	m.snap = msg.snap
	m.lists = &dashListing{}
	m.projectCursor = min(m.projectCursor, len(m.projects()))
	if m.pendingProjectID != "" {
		for i, p := range m.projects() {
			if p.ID == m.pendingProjectID {
				m.projectCursor = i + 1
				m.pendingProjectID = ""
			}
		}
	}
	before := m.selectedID
	m.ensureSelection()
	if m.sidebarSession != "" && m.sidebarSession != m.selectedID {
		m.sidebarSession = ""
	}
	if m.detailOpen {
		if sess, ok := m.selected(); ok {
			if sess.ID != before {
				m.detail = dashDetail{}
				m.detailLoading = true
			}
			cmds = append(cmds, m.fetchDetail(sess))
		} else {
			m.detailOpen = false
		}
	}
	return m, tea.Batch(cmds...)
}

func (m *dashModel) setFlash(text string, isErr bool) {
	m.flash = dashClean(text)
	m.flashErr = isErr
}

func (m dashModel) handleKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	keyName := msg.String()
	if m.mode == modeQuit {
		return m.handleQuitKey(keyName)
	}
	if keyName == "ctrl+c" {
		return m.requestQuit()
	}
	switch m.mode {
	case modeHelp:
		m.mode = modeBrowse
		return m, nil
	case modeFilter:
		return m.handleFilterKey(msg)
	case modeSend:
		return m.handleSendKey(msg)
	case modeKill:
		return m.handleKillKey(keyName)
	case modeSpawn:
		return m.handleSpawnKey(msg)
	case modeAddProject:
		return m.handleAddProjectKey(msg)
	case modeNewChat:
		return m.handleNewChatKey(msg)
	case modeChat:
		return m.handleChatKey(msg)
	case modeSettings:
		return m.handleSettingsKey(msg)
	case modeGit:
		return m.handleGitKey(msg)
	case modeOrchestrator:
		return m.handleOverviewKey(keyName)
	case modeDiff:
		return m.handleDiffKey(keyName)
	case modeArchive:
		return m.handleArchiveKey(keyName)
	case modeInbox:
		return m.handleInboxKey(keyName)
	}
	return m.handleBrowseKey(keyName)
}

func (m dashModel) handleBrowseKey(keyName string) (tea.Model, tea.Cmd) {
	m.flash = ""
	if m.boardOn() && m.focus == paneSessions && !m.detailOpen {
		if next, moved := m.moveBoard(keyName); moved {
			return next, nil
		}
	}
	switch keyName {
	case "b":
		return m.toggleBoard(), nil
	case "v":
		return m.beginOverview()
	case "q":
		return m.requestQuit()
	case "?":
		m.mode = modeHelp
	case "tab", "shift+tab":
		if m.focus == paneProjects {
			m.focus = paneSessions
		} else {
			m.focus = paneProjects
		}
	case "h", "left":
		m.focus = paneProjects
	case "l", "right":
		m.focus = paneSessions
	case "j", "down":
		return m.move(1)
	case "k", "up":
		return m.move(-1)
	case "g", "home":
		return m.move(-1 << 20)
	case "G", "end":
		return m.move(1 << 20)
	case "enter":
		if m.focus == paneProjects {
			switch {
			case m.sidebarSession != "":
				return m.beginChat()
			case m.projectCursor > 0 && m.prefs.OpenOrchestrator:
				return m.beginOrchestratorChat()
			}
			m.focus = paneSessions
			return m, nil
		}
		if m.detailOpen {
			return m.beginChat()
		}
		return m.openDetail()
	case "esc":
		switch {
		case m.detailOpen:
			m.detailOpen = false
		case m.filter.Value() != "":
			m.filter.SetValue("")
			m.ensureSelection()
		}
	case "/":
		m.mode = modeFilter
		m.focus = paneSessions
		focusCmd := m.filter.Focus()
		return m, focusCmd
	case "r":
		m.backend.Forget()
		cmd := m.startRefresh()
		return m, cmd
	case "d":
		sess, _ := m.selected()
		return m.beginDiff(sess.ID)
	case "A":
		return m.beginArchive()
	case "i":
		return m.beginInbox()
	case "m":
		return m.beginSend()
	case "x":
		return m.beginKill()
	case "n":
		return m.beginSpawn()
	case "a":
		return m.beginAddProject()
	case "c":
		return m.beginNewChat()
	case "o":
		return m.beginChat()
	case "O":
		return m.beginOrchestratorChat()
	case "p":
		sess, _ := m.selected()
		return m.beginGit(sess.ID)
	case "space":
		if m.focus == paneProjects {
			return m.toggleProject(), nil
		}
	case "s", ",":
		page := dashPageGeneral
		if projects := m.projects(); m.focus == paneProjects && m.projectCursor > 0 && m.projectCursor <= len(projects) {
			page = dashPageProject + projects[m.projectCursor-1].ID
		}
		return m.openSettings(page, false)
	case "t":
		next, cmd := m.openSettings(dashPageGeneral, false)
		if opened, ok := next.(dashModel); ok {
			next, _ = opened.activateSetting()
		}
		return next, cmd
	}
	return m, nil
}

func (m dashModel) move(delta int) (tea.Model, tea.Cmd) {
	if m.focus == paneProjects {
		rows := m.sidebarRows()
		at := m.sidebarIndex(rows)
		next := clampInt(at+delta, 0, len(rows)-1)
		if next != at {
			m.projectCursor = rows[next].project
			m.sidebarSession = rows[next].session.ID
			m.detailOpen = false
			m.selectedID = m.sidebarSession
			m.ensureSelection()
		}
		return m, nil
	}
	m.sidebarSession = ""
	visible := m.visibleSessions()
	if len(visible) == 0 {
		return m, nil
	}
	idx := clampInt(m.selectedIndex(visible)+delta, 0, len(visible)-1)
	if visible[idx].ID == m.selectedID {
		return m, nil
	}
	m.selectedID = visible[idx].ID
	if m.detailOpen {
		m.detail = dashDetail{}
		m.detailLoading = true
		return m, m.fetchDetail(visible[idx])
	}
	return m, nil
}

func (m dashModel) openDetail() (tea.Model, tea.Cmd) {
	sess, ok := m.selected()
	if !ok {
		return m, nil
	}
	if sess.Kind == "orchestrator" {
		return m.openOverview(sess.ID)
	}
	m.detailOpen = true
	if m.detail.SessionID != sess.ID {
		m.detail = dashDetail{}
	}
	m.detailLoading = true
	return m, m.fetchDetail(sess)
}

// requestQuit asks the planner whether this exit would stop a daemon with
// sessions mid-turn, and quits straight away when there is nothing to ask.
func (m dashModel) requestQuit() (tea.Model, tea.Cmd) {
	if m.planQuit == nil {
		m.exitChoice = exitAutomatic
		return m, tea.Quit
	}
	if m.busy == "Checking sessions…" {
		return m, nil
	}
	m.mode = modeBrowse
	m.busy = "Checking sessions…"
	plan, ctx := m.planQuit, m.ctx
	return m, func() tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, dashFetchTimeout)
		defer cancel()
		p, err := plan(ctx)
		return dashQuitPlanMsg{plan: p, err: err}
	}
}

// handleQuitKey answers the stop-the-daemon confirmation. Stopping is the
// default; ctrl+c leaves without stopping anything.
func (m dashModel) handleQuitKey(keyName string) (tea.Model, tea.Cmd) {
	switch keyName {
	case "enter", "s", "y":
		m.exitChoice = exitStopDaemon
		return m, tea.Quit
	case "k", "ctrl+c":
		m.exitChoice = exitKeepDaemon
		return m, tea.Quit
	case "esc", "c", "n", "q":
		m.mode = modeBrowse
		m.setFlash("Quit cancelled", false)
	}
	return m, nil
}

func (m dashModel) handleFilterKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "enter":
		m.mode = modeBrowse
		m.filter.Blur()
		return m, nil
	case "esc":
		m.mode = modeBrowse
		m.filter.Blur()
		m.filter.SetValue("")
		m.ensureSelection()
		return m, nil
	}
	var cmd tea.Cmd
	m.filter, cmd = m.filter.Update(msg)
	m.detailOpen = false
	m.ensureSelection()
	return m, cmd
}

func (m dashModel) actionBlocked() (dashModel, bool) {
	if m.busy != "" {
		m.setFlash("Wait for "+strings.ToLower(strings.TrimSuffix(m.busy, "…"))+" to finish", true)
		return m, true
	}
	if m.daemonDown {
		m.setFlash("The daemon is not reachable", true)
		return m, true
	}
	return m, false
}

func (m dashModel) beginSend() (tea.Model, tea.Cmd) {
	m, blocked := m.actionBlocked()
	if blocked {
		return m, nil
	}
	if _, ok := m.selected(); !ok {
		m.setFlash("Select a session first", true)
		return m, nil
	}
	m.mode = modeSend
	m.compose.Reset()
	focusCmd := m.compose.Focus()
	return m, focusCmd
}

func (m dashModel) handleSendKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		m.mode = modeBrowse
		m.compose.Blur()
		return m, nil
	case "enter":
		text := strings.TrimSpace(m.compose.Value())
		sess, ok := m.selected()
		if text == "" || !ok {
			return m, nil
		}
		m.mode = modeBrowse
		m.compose.Blur()
		m.busy = "Sending…"
		backend, ctx, id, label := m.backend, m.ctx, sess.ID, dashSessionTitle(sess)
		return m, func() tea.Msg {
			ctx, cancel := context.WithTimeout(ctx, commandTimeout)
			defer cancel()
			if err := backend.Send(ctx, id, text); err != nil {
				return dashActionMsg{err: err}
			}
			return dashActionMsg{text: "Message sent to " + label}
		}
	}
	var cmd tea.Cmd
	m.compose, cmd = m.compose.Update(msg)
	return m, cmd
}

func (m dashModel) beginKill() (tea.Model, tea.Cmd) {
	m, blocked := m.actionBlocked()
	if blocked {
		return m, nil
	}
	sess, ok := m.selected()
	if !ok {
		m.setFlash("Select a session first", true)
		return m, nil
	}
	m.mode = modeKill
	m.killTarget = sess.ID
	return m, nil
}

func (m dashModel) handleKillKey(keyName string) (tea.Model, tea.Cmd) {
	m.mode = modeBrowse
	target := m.killTarget
	m.killTarget = ""
	if keyName != "y" && keyName != "Y" {
		m.setFlash("Kill cancelled", false)
		return m, nil
	}
	m.busy = "Killing…"
	backend, ctx := m.backend, m.ctx
	return m, func() tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, commandTimeout)
		defer cancel()
		res, err := backend.Kill(ctx, target)
		if err != nil {
			return dashActionMsg{err: err}
		}
		id := res.SessionID
		if id == "" {
			id = target
		}
		switch {
		case res.CleanupPending:
			return dashActionMsg{text: fmt.Sprintf("Session %s killed (workspace cleanup pending)", id)}
		case res.Freed:
			return dashActionMsg{text: fmt.Sprintf("Session %s killed", id)}
		default:
			return dashActionMsg{text: fmt.Sprintf("Session %s killed (workspace preserved)", id)}
		}
	}
}

// spawnProject picks the project a new worker goes to: the sidebar's
// project, else the selected session's, else the only project in view.
func (m dashModel) spawnProject() string {
	projects := m.projects()
	if m.projectCursor > 0 && m.projectCursor <= len(projects) {
		return projects[m.projectCursor-1].ID
	}
	if sess, ok := m.selected(); ok && sess.ProjectID != "" {
		return sess.ProjectID
	}
	if len(projects) == 1 {
		return projects[0].ID
	}
	return ""
}

func (m dashModel) beginSpawn() (tea.Model, tea.Cmd) {
	m, blocked := m.actionBlocked()
	if blocked {
		return m, nil
	}
	project := m.spawnProject()
	if project == "" {
		m.setFlash("Select a project in the sidebar first", true)
		return m, nil
	}
	m.mode = modeSpawn
	m.spawnTarget = project
	m.spawnPick = dashSpawnChoice{}
	m.spawnName.SetValue("")
	m.spawnPrompt.Reset()
	agents := m.fetchAgents()
	next, focusCmd := m.focusSpawnField(spawnFieldName)
	return next, tea.Batch(focusCmd, agents)
}

func (m dashModel) handleSpawnKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		m.mode = modeBrowse
		m.spawnName.Blur()
		m.spawnPrompt.Blur()
		return m, nil
	case "tab":
		return m.focusSpawnField(m.spawnField + 1)
	case "shift+tab":
		return m.focusSpawnField(m.spawnField - 1)
	case "enter":
		if m.spawnField == spawnFieldName {
			return m.focusSpawnField(spawnFieldPrompt)
		}
		return m.submitSpawn()
	}
	var cmd tea.Cmd
	switch m.spawnField {
	case spawnFieldName:
		m.spawnName, cmd = m.spawnName.Update(msg)
	case spawnFieldPrompt:
		m.spawnPrompt, cmd = m.spawnPrompt.Update(msg)
	default:
		return m.pickSpawn(msg.String()), nil
	}
	return m, cmd
}

func (m dashModel) submitSpawn() (tea.Model, tea.Cmd) {
	name := strings.TrimSpace(m.spawnName.Value())
	if name == "" {
		m.setFlash("A task name is required", true)
		return m.focusSpawnField(spawnFieldName)
	}
	if utf8.RuneCountInString(name) > maxDisplayNameLen {
		m.setFlash(fmt.Sprintf("Task names are at most %d characters", maxDisplayNameLen), true)
		return m, nil
	}
	req := dashSpawnRequest{
		Project: m.spawnTarget, Name: name, Prompt: strings.TrimSpace(m.spawnPrompt.Value()),
		Agent: m.spawnPick.agent, Model: m.spawnPick.model, Effort: m.spawnPick.effort,
	}
	m.mode = modeBrowse
	m.spawnName.Blur()
	m.spawnPrompt.Blur()
	m.busy = "Starting worker…"
	m.flash = ""
	backend, ctx := m.backend, m.ctx
	return m, func() tea.Msg {
		sess, err := backend.Spawn(ctx, req)
		if err != nil {
			return dashActionMsg{err: err, selectID: sess.ID}
		}
		return dashActionMsg{text: fmt.Sprintf("Started %s (%s)", sess.ID, name), selectID: sess.ID}
	}
}

// updateInputs forwards non-key messages (cursor blink, paste) to the
// focused input.
func (m dashModel) updateInputs(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmd tea.Cmd
	switch m.mode {
	case modeFilter:
		m.filter, cmd = m.filter.Update(msg)
	case modeSend:
		m.compose, cmd = m.compose.Update(msg)
	case modeSpawn:
		switch m.spawnField {
		case spawnFieldName:
			m.spawnName, cmd = m.spawnName.Update(msg)
		case spawnFieldPrompt:
			m.spawnPrompt, cmd = m.spawnPrompt.Update(msg)
		}
	case modeAddProject:
		switch m.addField {
		case addFieldPath:
			m.addPath, cmd = m.addPath.Update(msg)
		case addFieldURL:
			m.addURL, cmd = m.addURL.Update(msg)
		}
	case modeNewChat:
		switch m.newChatField {
		case chatFieldAgent:
			m.newChatAgent, cmd = m.newChatAgent.Update(msg)
		case chatFieldMessage:
			m.newChatMessage, cmd = m.newChatMessage.Update(msg)
		}
	case modeChat:
		if m.answer.focused {
			m.answer.input, cmd = m.answer.input.Update(msg)
			break
		}
		m.chatCompose, cmd = m.chatCompose.Update(msg)
	case modeSettings:
		switch m.settings.edit {
		case editText:
			m.settings.input, cmd = m.settings.input.Update(msg)
		case editLines:
			m.settings.area, cmd = m.settings.area.Update(msg)
		}
	}
	return m, cmd
}

func (m *dashModel) layoutInputs() {
	w := max(m.mainWidth()-4, 10)
	m.compose.SetWidth(w)
	m.spawnPrompt.SetWidth(w)
	m.spawnName.SetWidth(w)
	m.addPath.SetWidth(w)
	m.addURL.SetWidth(w)
	m.newChatAgent.SetWidth(w)
	m.newChatMessage.SetWidth(w)
	m.chatCompose.SetWidth(w)
	m.answer.input.SetWidth(w)
	m.settings.input.SetWidth(w)
	m.settings.area.SetWidth(w)
	m.filter.SetWidth(max(m.width-4, 10))
}

// dashListing keeps the sorted projects and the listed sessions, which one
// keypress and one frame each need many times over.
type dashListing struct {
	projectsKept bool
	projects     []projectSummary
	sessionsKey  dashListingKey
	sessions     []dashSession
	sessionsKept bool
}

type dashListingKey struct {
	cursor int
	filter string
	board  bool
}

// projects returns the projects in sidebar order. Callers must not change it.
func (m dashModel) projects() []projectSummary {
	if !m.lists.projectsKept {
		m.lists.projectsKept, m.lists.projects = true, m.sortedProjects()
	}
	return m.lists.projects
}

func (m dashModel) sortedProjects() []projectSummary {
	out := append([]projectSummary(nil), m.snap.Projects...)
	sort.SliceStable(out, func(i, j int) bool {
		a, b := strings.ToLower(dashProjectName(out[i])), strings.ToLower(dashProjectName(out[j]))
		if a != b {
			return a < b
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// visibleSessions returns the sessions the main pane lists, grouped by
// project in sidebar order. Inside a project, orchestrators lead and workers
// follow newest first; the order never depends on status, so rows do not
// jump when a status changes. Callers must not change it.
func (m dashModel) visibleSessions() []dashSession {
	want := dashListingKey{cursor: m.projectCursor, filter: m.filter.Value(), board: m.boardOn()}
	if !m.lists.sessionsKept || m.lists.sessionsKey != want {
		m.lists.sessionsKey, m.lists.sessionsKept, m.lists.sessions = want, true, m.listSessions()
	}
	return m.lists.sessions
}

func (m dashModel) listSessions() []dashSession {
	projects := m.projects()
	rank := make(map[string]int, len(projects))
	for i, p := range projects {
		rank[p.ID] = i
	}
	scopeID := ""
	if m.projectCursor > 0 && m.projectCursor <= len(projects) {
		scopeID = projects[m.projectCursor-1].ID
	}
	query := strings.ToLower(strings.TrimSpace(m.filter.Value()))
	out := make([]dashSession, 0, len(m.snap.Sessions))
	for _, s := range m.snap.Sessions {
		if scopeID != "" && s.ProjectID != scopeID {
			continue
		}
		if query != "" && !strings.Contains(dashSearchText(s), query) {
			continue
		}
		if m.boardOn() && !dashOnBoard(s) {
			continue
		}
		out = append(out, s)
	}
	if m.boardOn() {
		dashSortBoard(out)
		return out
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		ra, oka := rank[a.ProjectID]
		rb, okb := rank[b.ProjectID]
		if !oka {
			ra = len(projects)
		}
		if !okb {
			rb = len(projects)
		}
		if ra != rb {
			return ra < rb
		}
		if a.ProjectID != b.ProjectID {
			return a.ProjectID < b.ProjectID
		}
		if (a.Kind == "orchestrator") != (b.Kind == "orchestrator") {
			return a.Kind == "orchestrator"
		}
		if !a.CreatedAt.Equal(b.CreatedAt) {
			return a.CreatedAt.After(b.CreatedAt)
		}
		return a.ID < b.ID
	})
	return out
}

func dashSearchText(s dashSession) string {
	parts := make([]string, 0, 8+len(s.PRList))
	parts = append(parts, s.ID, s.DisplayName, s.ProjectID, s.Harness, s.Branch, s.DisplayStatus, s.Status, sessionRole(s.sessionDTO))
	for _, pr := range s.PRList {
		parts = append(parts, fmt.Sprintf("#%d", pr.Number))
	}
	return strings.ToLower(strings.Join(parts, " "))
}

func (m dashModel) selectedIndex(visible []dashSession) int {
	for i, s := range visible {
		if s.ID == m.selectedID {
			return i
		}
	}
	return 0
}

func (m dashModel) selected() (dashSession, bool) {
	for _, s := range m.visibleSessions() {
		if s.ID == m.selectedID {
			return s, true
		}
	}
	return dashSession{}, false
}

// ensureSelection keeps the selection on a visible session, falling back to
// the first one so the cursor never points at nothing.
func (m *dashModel) ensureSelection() {
	visible := m.visibleSessions()
	for _, s := range visible {
		if s.ID == m.selectedID {
			return
		}
	}
	if len(visible) == 0 {
		m.selectedID = ""
		return
	}
	m.selectedID = visible[0].ID
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
