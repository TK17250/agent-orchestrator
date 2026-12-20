package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"github.com/google/uuid"
)

// dashProjectSource is where a project added from the dashboard comes from:
// the same three choices as the desktop app's add-project flow.
type dashProjectSource int

const (
	// projectSourceNew creates an empty folder and initializes Git in it.
	projectSourceNew dashProjectSource = iota
	// projectSourceFolder registers a folder that already exists.
	projectSourceFolder
	// projectSourceClone clones a Git remote into a parent folder.
	projectSourceClone
)

var dashProjectSources = []dashProjectSource{projectSourceNew, projectSourceFolder, projectSourceClone}

func (s dashProjectSource) label() string {
	switch s {
	case projectSourceFolder:
		return "Open existing folder"
	case projectSourceClone:
		return "Clone from Git"
	default:
		return "Create new project"
	}
}

func (s dashProjectSource) pathLabel() string {
	switch s {
	case projectSourceFolder:
		return "Folder"
	case projectSourceClone:
		return "Clone into"
	default:
		return "New folder"
	}
}

func (s dashProjectSource) pathPlaceholder() string {
	switch s {
	case projectSourceFolder:
		return "Existing folder, e.g. ~/code/web"
	case projectSourceClone:
		return "Parent folder for the clone, e.g. ~/code"
	default:
		return "Folder to create, e.g. ~/code/my-app"
	}
}

// dashAddProjectRequest is one add-project submission.
type dashAddProjectRequest struct {
	Source dashProjectSource
	// Path is the folder to create, the folder to open, or the parent folder
	// a clone goes into.
	Path      string
	RemoteURL string
	// InitGit initializes Git (and a first commit) in an existing folder the
	// daemon refused as not ready, after the user agreed to it.
	InitGit bool
}

// dashAddProjectResult reports what an add-project submission did.
type dashAddProjectResult struct {
	ProjectID string
	Path      string
	// Reused is true when the folder was already a registered project.
	Reused bool
	// NeedsGitInit is set, with nothing registered, when the folder is not a
	// Git repository with a commit yet; Problem carries the daemon's reason.
	NeedsGitInit bool
	Problem      string
	// OrchestratorID is the project's orchestrator, started (or reused) the
	// way the desktop app does right after adding a project.
	OrchestratorID string
	// OrchestratorErr reports an orchestrator that did not start; the project
	// itself is registered.
	OrchestratorErr error
}

type dashInitializeRequest struct {
	Path     string `json:"path"`
	Create   bool   `json:"create,omitempty"`
	CreateID string `json:"createId,omitempty"`
}

type dashCloneRequest struct {
	RemoteURL         string `json:"remoteUrl"`
	DestinationParent string `json:"destinationParent"`
}

// dashChatStandalone is the new-chat target for a chat outside any project.
const dashChatStandalone = ""

// dashCreateTimeout bounds a create action. A clone can take minutes.
const dashCreateTimeout = 10 * time.Minute

// dashAbsPath expands a leading ~ and makes path absolute against the
// current directory, as `ao project add --path` does.
func dashAbsPath(path string) (string, error) {
	path = strings.TrimSpace(path)
	if path == "~" || strings.HasPrefix(path, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		path = filepath.Join(home, strings.TrimPrefix(path, "~"))
	}
	return filepath.Abs(path)
}

// AddProject registers a project the way the desktop app's add-project flow
// does: POST /projects/initialize (create) for a new folder, POST /projects
// for an existing one, POST /projects/clone for a remote, and then POST
// /orchestrators so the project has its orchestrator.
func (b httpDashBackend) AddProject(ctx context.Context, req dashAddProjectRequest) (dashAddProjectResult, error) {
	if strings.TrimSpace(req.Path) == "" {
		return dashAddProjectResult{}, errors.New("a folder is required")
	}
	path, err := dashAbsPath(req.Path)
	if err != nil {
		return dashAddProjectResult{}, err
	}
	var project projectDetails
	var reused bool
	switch req.Source {
	case projectSourceNew:
		var created struct {
			Path string `json:"path"`
		}
		// The create id lets the daemon resume this folder on a retry instead
		// of failing on the folder it made itself.
		init := dashInitializeRequest{Path: path, Create: true, CreateID: "dash-" + uuid.NewString()}
		if err := b.c.postSetupJSON(ctx, "projects/initialize", init, &created); err != nil {
			return dashAddProjectResult{}, err
		}
		project, reused, err = b.registerProject(ctx, cmp.Or(created.Path, path))
	case projectSourceFolder:
		if req.InitGit {
			if err := b.c.postSetupJSON(ctx, "projects/initialize", dashInitializeRequest{Path: path}, nil); err != nil {
				return dashAddProjectResult{}, err
			}
		}
		project, reused, err = b.registerProject(ctx, path)
		var apiErr apiResponseError
		if !req.InitGit && errors.As(err, &apiErr) && (apiErr.ErrorBody.Code == "NOT_A_GIT_REPO" || apiErr.ErrorBody.Code == "PROJECT_UNBORN") {
			return dashAddProjectResult{Path: path, NeedsGitInit: true, Problem: apiErr.ErrorBody.Message}, nil
		}
	case projectSourceClone:
		remote := strings.TrimSpace(req.RemoteURL)
		if remote == "" {
			return dashAddProjectResult{}, errors.New("a Git URL is required")
		}
		var res projectResult
		err = b.c.postSetupJSON(ctx, "projects/clone", dashCloneRequest{RemoteURL: remote, DestinationParent: path}, &res)
		project = res.Project
	default:
		return dashAddProjectResult{}, fmt.Errorf("unknown project source %d", req.Source)
	}
	if err != nil {
		return dashAddProjectResult{}, err
	}
	if project.ID == "" {
		return dashAddProjectResult{}, errors.New("daemon returned no project")
	}
	res := dashAddProjectResult{ProjectID: project.ID, Path: project.Path, Reused: reused}
	var ensured struct {
		Orchestrator struct {
			ID string `json:"id"`
		} `json:"orchestrator"`
	}
	if err := b.c.postSetupJSON(ctx, "orchestrators", spawnOrchestratorAPIRequest{ProjectID: project.ID}, &ensured); err != nil {
		res.OrchestratorErr = err
	} else {
		res.OrchestratorID = ensured.Orchestrator.ID
	}
	return res, nil
}

// registerProject adds path as a project, reusing the project already
// registered for it (under any spelling of the path) as `ao setup` does.
func (b httpDashBackend) registerProject(ctx context.Context, path string) (projectDetails, bool, error) {
	var added projectResult
	err := b.c.postJSON(ctx, "projects", addProjectRequest{Path: path}, &added)
	var apiErr apiResponseError
	if errors.As(err, &apiErr) && apiErr.ErrorBody.Code == "PATH_ALREADY_REGISTERED" {
		existing, found, findErr := b.c.findProjectByPath(ctx, path)
		if findErr != nil {
			return projectDetails{}, false, findErr
		}
		if !found {
			return projectDetails{}, false, err
		}
		return existing, true, nil
	}
	return added.Project, false, err
}

// NewChat starts a chat the way the desktop app's new-task composer does: in a
// project, POST /orchestrators/delegate starts one worker named from the
// message; outside one, POST /sessions starts a standalone worker on agent.
func (b httpDashBackend) NewChat(ctx context.Context, projectID, agent, message string) (string, error) {
	message = strings.TrimSpace(message)
	agent = strings.TrimSpace(agent)
	if projectID == dashChatStandalone {
		if agent == "" {
			return "", errors.New("a standalone chat needs an agent, such as claude-code or codex")
		}
		res, err := b.c.submitSpawn(ctx, spawnRequest{
			Kind:                "worker",
			Harness:             agent,
			Prompt:              message,
			DisplayName:         dashChatName(message),
			DisplayNameExplicit: true,
		})
		return res.Session.ID, err
	}
	req := struct {
		ClientRequestID string `json:"clientRequestId"`
		ProjectID       string `json:"projectId"`
		Brief           string `json:"brief"`
		Agent           string `json:"agent,omitempty"`
	}{ClientRequestID: newTaskClientMessageID(), ProjectID: projectID, Brief: message, Agent: agent}
	var out struct {
		WorkerID string `json:"workerId"`
	}
	err := b.c.postSetupJSON(ctx, "orchestrators/delegate", req, &out)
	var apiErr apiResponseError
	if err != nil && !errors.As(err, &apiErr) && ctx.Err() == nil {
		// The reply was lost, not refused: the same client request id returns
		// the worker the first call may have started instead of a second one.
		err = b.c.postSetupJSON(ctx, "orchestrators/delegate", req, &out)
	}
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(out.WorkerID) == "" {
		return "", errors.New("daemon returned no session for the new chat")
	}
	return out.WorkerID, nil
}

// dashChatName names a standalone chat from the first line of its message.
func dashChatName(message string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(message), "\n")
	line = dashClean(line)
	if utf8.RuneCountInString(line) > maxDisplayNameLen {
		line = string([]rune(line)[:maxDisplayNameLen-1]) + "…"
	}
	return cmp.Or(line, "Standalone chat")
}

// dashProjectAddedMsg reports an add-project submission.
type dashProjectAddedMsg struct {
	req dashAddProjectRequest
	res dashAddProjectResult
	err error
}

// dashChatStartedMsg reports a new chat.
type dashChatStartedMsg struct {
	sessionID string
	err       error
}

func newDashInput(placeholder string) textinput.Model {
	in := textinput.New()
	in.Prompt = ""
	in.Placeholder = placeholder
	return in
}

// addProjectFields lists the add-project form's fields in tab order for the
// chosen source; 0 is always the source picker.
func (m dashModel) addProjectFields() []int {
	if m.addSource == projectSourceClone {
		return []int{addFieldSource, addFieldURL, addFieldPath}
	}
	return []int{addFieldSource, addFieldPath}
}

const (
	addFieldSource = iota
	addFieldURL
	addFieldPath
)

func (m dashModel) beginAddProject() (tea.Model, tea.Cmd) {
	m, blocked := m.actionBlocked()
	if blocked {
		return m, nil
	}
	m.mode = modeAddProject
	m.addConfirmInit = false
	m.addPath.SetValue("")
	m.addURL.SetValue("")
	m.addPath.Placeholder = m.addSource.pathPlaceholder()
	return m.focusAddField(addFieldPath)
}

func (m dashModel) focusAddField(field int) (tea.Model, tea.Cmd) {
	m.addField = field
	m.addPath.Blur()
	m.addURL.Blur()
	var focusCmd tea.Cmd
	switch field {
	case addFieldPath:
		focusCmd = m.addPath.Focus()
	case addFieldURL:
		focusCmd = m.addURL.Focus()
	}
	return m, focusCmd
}

func (m dashModel) stepAddField(delta int) (tea.Model, tea.Cmd) {
	fields := m.addProjectFields()
	idx := 0
	for i, f := range fields {
		if f == m.addField {
			idx = i
		}
	}
	idx = (idx + delta + len(fields)) % len(fields)
	return m.focusAddField(fields[idx])
}

func (m dashModel) handleAddProjectKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	keyName := msg.String()
	if m.addConfirmInit {
		m.addConfirmInit = false
		if keyName == "y" || keyName == "Y" || keyName == "enter" {
			return m.submitAddProject(true)
		}
		m.mode = modeBrowse
		m.setFlash("Git was not initialized; nothing was added", false)
		return m, nil
	}
	switch keyName {
	case "esc":
		m.mode = modeBrowse
		m.addPath.Blur()
		m.addURL.Blur()
		return m, nil
	case "tab", "down":
		return m.stepAddField(1)
	case "shift+tab", "up":
		return m.stepAddField(-1)
	case "enter":
		fields := m.addProjectFields()
		if m.addField != fields[len(fields)-1] {
			return m.stepAddField(1)
		}
		return m.submitAddProject(false)
	}
	if m.addField == addFieldSource {
		// Arrows only: a letter typed here by mistake must not change it.
		switch keyName {
		case "left":
			return m.cycleAddSource(-1), nil
		case "right":
			return m.cycleAddSource(1), nil
		}
		return m, nil
	}
	var cmd tea.Cmd
	if m.addField == addFieldURL {
		m.addURL, cmd = m.addURL.Update(msg)
	} else {
		m.addPath, cmd = m.addPath.Update(msg)
	}
	return m, cmd
}

func (m dashModel) cycleAddSource(delta int) dashModel {
	n := len(dashProjectSources)
	m.addSource = dashProjectSources[(int(m.addSource)+delta+n)%n]
	m.addPath.Placeholder = m.addSource.pathPlaceholder()
	return m
}

func (m dashModel) submitAddProject(initGit bool) (tea.Model, tea.Cmd) {
	req := dashAddProjectRequest{
		Source:    m.addSource,
		Path:      strings.TrimSpace(m.addPath.Value()),
		RemoteURL: strings.TrimSpace(m.addURL.Value()),
		InitGit:   initGit,
	}
	if req.Source == projectSourceClone && req.RemoteURL == "" {
		m.setFlash("A Git URL is required", true)
		return m.focusAddField(addFieldURL)
	}
	if req.Path == "" {
		m.setFlash("A folder is required", true)
		return m.focusAddField(addFieldPath)
	}
	m.mode = modeBrowse
	m.addPath.Blur()
	m.addURL.Blur()
	m.flash = ""
	switch {
	case req.Source == projectSourceClone:
		m.busy = "Cloning…"
	case req.Source == projectSourceNew || initGit:
		m.busy = "Creating project…"
	default:
		m.busy = "Adding project…"
	}
	backend, ctx := m.backend, m.ctx
	return m, func() tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, dashCreateTimeout)
		defer cancel()
		res, err := backend.AddProject(ctx, req)
		return dashProjectAddedMsg{req: req, res: res, err: err}
	}
}

func (m dashModel) applyProjectAdded(msg dashProjectAddedMsg) (tea.Model, tea.Cmd) {
	m.busy = ""
	if msg.err != nil {
		m.setFlash(msg.err.Error(), true)
		return m, nil
	}
	res := msg.res
	if res.NeedsGitInit {
		// Ask before running git in someone's folder, as the desktop does.
		m.mode = modeAddProject
		m.addConfirmInit = true
		m.addProblem = res.Problem
		m.addSource = msg.req.Source
		m.addPath.SetValue(msg.req.Path)
		return m, nil
	}
	verb := "Added"
	if res.Reused {
		verb = "Opened"
	}
	text := fmt.Sprintf("%s project %s", verb, res.ProjectID)
	isErr := false
	switch {
	case res.OrchestratorErr != nil:
		text += "; its orchestrator did not start: " + res.OrchestratorErr.Error()
		isErr = true
	case res.OrchestratorID != "":
		text += "; orchestrator " + res.OrchestratorID
	}
	m.setFlash(text, isErr)
	m.pendingProjectID = res.ProjectID
	m.filter.SetValue("")
	if res.OrchestratorID != "" {
		m.selectedID = res.OrchestratorID
	}
	m.focus = paneSessions
	cmd := m.startRefresh()
	return m, cmd
}

// newChatTargets lists the projects a new chat can go to, then standalone.
func (m dashModel) newChatTargets() []string {
	projects := m.projects()
	out := make([]string, 0, len(projects)+1)
	for _, p := range projects {
		out = append(out, p.ID)
	}
	return append(out, dashChatStandalone)
}

func (m dashModel) chatTargetLabel(id string) string {
	if id == dashChatStandalone {
		return "Standalone (no project)"
	}
	for _, p := range m.snap.Projects {
		if p.ID == id {
			return dashProjectName(p)
		}
	}
	return id
}

// recentHarness is the agent of the newest session in view: a sensible
// default for a standalone chat, which has no project to take one from.
func (m dashModel) recentHarness() string {
	var newest dashSession
	for _, s := range m.snap.Sessions {
		if s.Harness != "" && (newest.ID == "" || s.CreatedAt.After(newest.CreatedAt)) {
			newest = s
		}
	}
	return newest.Harness
}

const (
	chatFieldTarget = iota
	chatFieldAgent
	chatFieldMessage
)

func (m dashModel) beginNewChat() (tea.Model, tea.Cmd) {
	m, blocked := m.actionBlocked()
	if blocked {
		return m, nil
	}
	m.mode = modeNewChat
	m.newChatTarget = m.spawnProject()
	if m.scope != "" {
		m.newChatTarget = m.scope
	}
	m.newChatAgent.SetValue("")
	m.syncNewChatAgent()
	m.newChatMessage.Reset()
	return m.focusNewChatField(chatFieldMessage)
}

// syncNewChatAgent fills in an agent for a standalone chat, which has no
// project default to fall back on.
func (m *dashModel) syncNewChatAgent() {
	if m.newChatTarget == dashChatStandalone {
		m.newChatAgent.Placeholder = "Agent, e.g. claude-code or codex"
		if m.newChatAgent.Value() == "" {
			m.newChatAgent.SetValue(m.recentHarness())
		}
		return
	}
	m.newChatAgent.Placeholder = "Project default"
}

func (m dashModel) focusNewChatField(field int) (tea.Model, tea.Cmd) {
	m.newChatField = field
	m.newChatAgent.Blur()
	m.newChatMessage.Blur()
	var focusCmd tea.Cmd
	switch field {
	case chatFieldAgent:
		focusCmd = m.newChatAgent.Focus()
	case chatFieldMessage:
		focusCmd = m.newChatMessage.Focus()
	}
	return m, focusCmd
}

func (m dashModel) handleNewChatKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	keyName := msg.String()
	switch keyName {
	case "esc":
		m.mode = modeBrowse
		m.newChatAgent.Blur()
		m.newChatMessage.Blur()
		return m, nil
	case "tab":
		return m.focusNewChatField((m.newChatField + 1) % 3)
	case "shift+tab":
		return m.focusNewChatField((m.newChatField + 2) % 3)
	case "enter":
		if m.newChatField != chatFieldMessage {
			return m.focusNewChatField(m.newChatField + 1)
		}
		return m.submitNewChat()
	}
	switch m.newChatField {
	case chatFieldTarget:
		targets := m.newChatTargets()
		delta := 0
		switch keyName {
		case "left":
			delta = -1
		case "right":
			delta = 1
		}
		if delta != 0 {
			idx := 0
			for i, t := range targets {
				if t == m.newChatTarget {
					idx = i
				}
			}
			m.newChatTarget = targets[(idx+delta+len(targets))%len(targets)]
			m.syncNewChatAgent()
		}
		return m, nil
	case chatFieldAgent:
		var cmd tea.Cmd
		m.newChatAgent, cmd = m.newChatAgent.Update(msg)
		return m, cmd
	}
	var cmd tea.Cmd
	m.newChatMessage, cmd = m.newChatMessage.Update(msg)
	return m, cmd
}

func (m dashModel) submitNewChat() (tea.Model, tea.Cmd) {
	message := strings.TrimSpace(m.newChatMessage.Value())
	if message == "" {
		m.setFlash("Write the first message", true)
		return m, nil
	}
	target, agent := m.newChatTarget, strings.TrimSpace(m.newChatAgent.Value())
	if target == dashChatStandalone && agent == "" {
		m.setFlash("A standalone chat needs an agent", true)
		return m.focusNewChatField(chatFieldAgent)
	}
	m.mode = modeBrowse
	m.newChatAgent.Blur()
	m.newChatMessage.Blur()
	m.busy = "Starting chat…"
	m.flash = ""
	backend, ctx := m.backend, m.ctx
	return m, func() tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, dashCreateTimeout)
		defer cancel()
		id, err := backend.NewChat(ctx, target, agent, message)
		return dashChatStartedMsg{sessionID: id, err: err}
	}
}

func (m dashModel) applyChatStarted(msg dashChatStartedMsg) (tea.Model, tea.Cmd) {
	m.busy = ""
	if msg.err != nil && msg.sessionID == "" {
		m.setFlash(msg.err.Error(), true)
		return m, nil
	}
	if msg.err != nil {
		// A failed start still leaves a session with its reason behind.
		m.setFlash(msg.err.Error(), true)
	}
	m.selectedID = msg.sessionID
	refresh := m.startRefresh()
	next, open := m.openChat(msg.sessionID)
	return next, tea.Batch(refresh, open)
}
