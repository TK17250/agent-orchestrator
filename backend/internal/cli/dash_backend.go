package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

// dashBackend is everything `ao dash` reads from or asks of the daemon. The
// production implementation is a thin wrapper over the same loopback HTTP
// helpers the other commands use; tests substitute a fake.
type dashBackend interface {
	Snapshot(ctx context.Context, project string) (dashSnapshot, error)
	Detail(ctx context.Context, sess dashSession) (dashDetail, error)
	Send(ctx context.Context, sessionID, message string) error
	Kill(ctx context.Context, sessionID string) (killSessionResponse, error)
	Spawn(ctx context.Context, req dashSpawnRequest) (spawnedSession, error)
	// Agents lists the installed agents, and Models what one of them offers.
	Agents(ctx context.Context) ([]dashOption, error)
	Models(ctx context.Context, agent, project string) ([]agentModel, error)
	// AddProject creates, opens or clones a project and starts its
	// orchestrator, like the desktop app's add-project flow.
	AddProject(ctx context.Context, req dashAddProjectRequest) (dashAddProjectResult, error)
	// NewChat starts a chat in a project, or a standalone one when projectID
	// is empty, and returns its session id.
	NewChat(ctx context.Context, projectID, agent, message string) (string, error)
	// Conversation reads a session's chat transcript. waiting looks for what its
	// subagents ask too.
	Conversation(ctx context.Context, sessionID string, waiting bool) (dashConversation, error)
	// Answer resolves an approval or a question.
	Answer(ctx context.Context, answer dashAnswer) error
	// StopTurn interrupts what the session's agent is doing.
	StopTurn(ctx context.Context, sessionID string) error
	// Changes lists the files a session changed, and Patch reads one's diff.
	Changes(ctx context.Context, sessionID string) (dashChangeList, error)
	Patch(ctx context.Context, sessionID, scope string, file dashDiffFile) (dashPatch, error)
	// Archived reads a page of terminated sessions, newest first.
	Archived(ctx context.Context, project, cursor string) (dashArchivePage, error)
	Restore(ctx context.Context, sessionID string) error
	DeleteSession(ctx context.Context, sessionID string) error
	// Inbox reads a page of notifications, newest first.
	Inbox(ctx context.Context, cursor string) (dashInboxPage, error)
	ReadNotifications(ctx context.Context, ids []string) error
	// DismissNotification deletes one notification, or all of them for "".
	DismissNotification(ctx context.Context, id string) error
	// Overview reads what an orchestrator is doing and its workers' reports.
	Overview(ctx context.Context, orch dashSession) (dashOverview, error)
	// SendChat posts a person's message to a chat session.
	SendChat(ctx context.Context, sessionID, text string) error
	// StartOrchestrator starts a project's orchestrator, or returns the running
	// one, and returns its session id.
	StartOrchestrator(ctx context.Context, projectID string) (string, error)
	// GitState reads a session's branch, changed files and pull requests.
	GitState(ctx context.Context, sessionID string) (dashGitState, error)
	// WatchWorkspace has the daemon follow a session's worktree until ctx ends.
	WatchWorkspace(ctx context.Context, sessionID string)
	// GitMessage asks the session's agent to do a git step.
	GitMessage(ctx context.Context, sessionID, message string) error
	LoadPRDetails(ctx context.Context, pr dashPullRequest) error
	// PRAction changes a pull request on the provider.
	PRAction(ctx context.Context, pr dashPullRequest, action, method string) (string, error)
	// Forget makes the next Snapshot read everything again.
	Forget()
	// Settings reads one page of the settings view.
	Settings(ctx context.Context, page string) ([]dashSetting, error)
	// SleepIdleChats sets whether idle chat agents are stopped to free memory.
	SleepIdleChats(ctx context.Context, on bool) error
	// FollowTerminal shows a session's terminal on screen until ctx ends.
	FollowTerminal(ctx context.Context, handle string, cols, rows int, screen *dashScreen)
	// Watch follows the daemon's change stream until ctx ends, reporting
	// connection state and coalesced change signals on out.
	Watch(ctx context.Context, project string, out chan<- dashStreamEvent)
}

// dashSessionDTO extends the shared session mirror with the board fields the
// daemon already derives for the desktop app: the Kanban lane and the
// renderable status phrase. The CLI never derives these itself.
type dashSessionDTO struct {
	sessionDTO
	Model          string    `json:"model,omitempty"`
	KanbanColumn   string    `json:"kanbanColumn,omitempty"`
	DisplayStatus  string    `json:"displayStatus,omitempty"`
	ProvisionState string    `json:"provisionState,omitempty"`
	LastEventAt    time.Time `json:"lastEventAt"`
	// ChatProviderPreserved reports a live persistent Chat host that outlives
	// the daemon; false also covers unknown ownership.
	ChatProviderPreserved bool   `json:"chatProviderPreserved"`
	NeedsResume           bool   `json:"needsResume"`
	TerminalHandleID      string `json:"terminalHandleId"`
	// BotWorker is set when a bot's home session started this one.
	BotWorker bool `json:"-"`
}

type dashSessionListResponse struct {
	Sessions []dashSessionDTO `json:"sessions"`
}

// dashSession is one session row: the daemon read model plus its PR summary.
type dashSession struct {
	dashSessionDTO
	PRList []sessionListPR
	// PRURLs keeps the PR links from the session read model by number.
	PRURLs map[int]string
	// PRStates keeps open/merged/closed/draft from the read model by number.
	PRStates map[int]string
}

type dashSnapshot struct {
	Projects []projectSummary
	Sessions []dashSession
	// DaemonRole describes who started the daemon, for the header.
	DaemonRole string
	// Unread counts the notifications not seen yet.
	Unread int
}

// dashReport mirrors controllers.ReportResponse.
type dashReport struct {
	ID          string    `json:"id"`
	SessionID   string    `json:"sessionId"`
	ProjectID   string    `json:"projectId"`
	State       string    `json:"state,omitempty"`
	Note        string    `json:"note,omitempty"`
	Message     string    `json:"message,omitempty"`
	CreatedAt   time.Time `json:"createdAt"`
	RepeatCount int64     `json:"repeatCount"`
	Outputs     []struct {
		Kind      string `json:"kind"`
		Reference string `json:"reference"`
		Label     string `json:"label,omitempty"`
	} `json:"outputs,omitempty"`
}

type dashReportListResponse struct {
	Reports []dashReport `json:"reports"`
}

// dashDetail is the secondary read for the session detail view.
type dashDetail struct {
	SessionID  string
	Reports    []dashReport         // newest first
	Turns      []domain.HandoffTurn // newest first
	TurnsTotal int
	// Problems lists the parts that could not be read; the rest still renders.
	Problems []string
}

// dashStreamEvent is one signal from the change-stream watcher.
type dashStreamEvent struct {
	// Connected reports whether the stream is currently attached.
	Connected bool
	// Changed reports that the daemon published a relevant change.
	Changed bool
	// Sessions are the changed sessions' ids, separated by spaces; "" when a
	// change names none.
	Sessions string
}

// concerns reports whether the change can be about session id.
func (e dashStreamEvent) concerns(id string) bool {
	return e.Changed && (e.Sessions == "" || dashNames(e.Sessions, id))
}

const (
	dashDetailReports = 5
	dashDetailTurns   = 3
	// dashStreamMaxBackoff caps the reconnect delay after the stream drops.
	dashStreamMaxBackoff = 15 * time.Second
)

type httpDashBackend struct {
	c *commandContext
	// daemon, when set, reports the daemon role for the header.
	daemon *dashDaemon
	// prs, when set, reuses PR summaries between refreshes.
	prs *dashPRCache
	// lists, when set, reuses the lists a refresh reads.
	lists *dashListCache
}

const (
	// dashPRCacheTTL keeps a summary shorter than dashPollLive, so every
	// safety-net refresh still reads it again.
	dashPRCacheTTL = 25 * time.Second
	// dashPRCacheLiveTTL applies while the change stream announces PR changes.
	dashPRCacheLiveTTL = 5 * time.Minute
)

// dashPRCache keeps each session's PR summaries while its PR facts in the
// session list are unchanged, so a refresh is not one more request per PR.
type dashPRCache struct {
	mu      sync.Mutex
	entries map[string]dashPRCacheEntry
	live    bool
}

func (c *dashPRCache) setLive(live bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.live = live
	// Changes before the stream was attached were not announced.
	c.entries = nil
}

// forget drops a session's summaries, or all of them for "".
func (c *dashPRCache) forget(sessionID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if sessionID == "" {
		c.entries = nil
		return
	}
	delete(c.entries, sessionID)
}

type dashPRCacheEntry struct {
	facts     []sessionPRDTO
	summaries []sessionPRSummaryDTO
	at        time.Time
}

func (b httpDashBackend) prSummaries(ctx context.Context, sessions []sessionDTO) (map[string][]sessionPRSummaryDTO, error) {
	if b.prs == nil {
		return b.c.listSessionPRSummaries(ctx, sessions)
	}
	now := b.c.deps.Now()
	b.prs.mu.Lock()
	defer b.prs.mu.Unlock()
	ttl := dashPRCacheTTL
	if b.prs.live {
		ttl = dashPRCacheLiveTTL
	}
	out := map[string][]sessionPRSummaryDTO{}
	entries := make(map[string]dashPRCacheEntry, len(b.prs.entries))
	var stale []sessionDTO
	for _, s := range sessions {
		if len(s.PRs) == 0 {
			continue
		}
		if e, ok := b.prs.entries[s.ID]; ok && now.Sub(e.at) < ttl && slices.Equal(e.facts, s.PRs) {
			entries[s.ID], out[s.ID] = e, e.summaries
			continue
		}
		stale = append(stale, s)
	}
	fresh, err := b.c.listSessionPRSummaries(ctx, stale)
	if err != nil {
		return nil, err
	}
	for _, s := range stale {
		if prs, ok := fresh[s.ID]; ok {
			entries[s.ID], out[s.ID] = dashPRCacheEntry{facts: s.PRs, summaries: prs, at: now}, prs
		}
	}
	b.prs.entries = entries
	return out, nil
}

func (b httpDashBackend) Snapshot(ctx context.Context, project string) (dashSnapshot, error) {
	projects, list, unread, err := b.readLists(ctx, project)
	if err != nil {
		return dashSnapshot{}, err
	}
	snap := dashSnapshot{Projects: projects.Projects, Unread: unread}
	if b.daemon != nil {
		snap.DaemonRole = b.daemon.Role()
	}
	if project != "" {
		snap.Projects = nil
		for _, p := range projects.Projects {
			if p.ID == project {
				snap.Projects = []projectSummary{p}
			}
		}
		if len(snap.Projects) == 0 {
			return dashSnapshot{}, usageError{fmt.Errorf("project %q is not registered; see `ao project ls`", project)}
		}
	}

	base := make([]sessionDTO, 0, len(list.Sessions))
	for _, s := range list.Sessions {
		base = append(base, s.sessionDTO)
	}
	summaries, err := b.prSummaries(ctx, base)
	if err != nil {
		return dashSnapshot{}, err
	}
	bots := map[string]bool{}
	for _, s := range list.Sessions {
		bots[s.ID] = s.Kind == "bot"
	}
	snap.Sessions = make([]dashSession, 0, len(list.Sessions))
	for _, s := range list.Sessions {
		s.BotWorker = bots[s.ParentSessionID]
		row := dashSession{dashSessionDTO: s, PRList: listPRsForSession(s.sessionDTO, summaries[s.ID])}
		if len(s.PRs) > 0 {
			row.PRURLs = make(map[int]string, len(s.PRs))
			row.PRStates = make(map[int]string, len(s.PRs))
			for _, pr := range s.PRs {
				row.PRURLs[pr.Number] = pr.URL
				row.PRStates[pr.Number] = pr.State
			}
		}
		snap.Sessions = append(snap.Sessions, row)
	}
	return snap, nil
}

func (b httpDashBackend) Detail(ctx context.Context, sess dashSession) (dashDetail, error) {
	detail := dashDetail{SessionID: sess.ID}
	if sess.ProjectID != "" {
		var reports dashReportListResponse
		params := url.Values{}
		params.Set("projectId", sess.ProjectID)
		if err := b.c.getJSON(ctx, apiPath("reports", params), &reports); err != nil {
			if errors.Is(err, errDaemonUnavailable) {
				return dashDetail{}, err
			}
			detail.Problems = append(detail.Problems, "reports: "+err.Error())
		} else {
			detail.Reports = latestSessionReports(reports.Reports, sess.ID, dashDetailReports)
		}
	}
	var history sessionHistoryResponse
	query := url.Values{"offset": {"0"}, "limit": {fmt.Sprint(dashDetailTurns)}}
	if err := b.c.getJSON(ctx, "sessions/"+url.PathEscape(sess.ID)+"/history?"+query.Encode(), &history); err != nil {
		if errors.Is(err, errDaemonUnavailable) {
			return dashDetail{}, err
		}
		detail.Problems = append(detail.Problems, "turns: "+err.Error())
	} else {
		detail.Turns = history.Turns
		detail.TurnsTotal = history.Total
	}
	return detail, nil
}

// latestSessionReports keeps one session's newest reports, newest first.
func latestSessionReports(all []dashReport, sessionID string, limit int) []dashReport {
	out := make([]dashReport, 0, limit)
	for _, r := range all {
		if r.SessionID == sessionID {
			out = append(out, r)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

// Send uses the same daemon route and sender attribution as `ao send`.
func (b httpDashBackend) Send(ctx context.Context, sessionID, message string) error {
	return b.sendWaking(ctx, sessionID, func() error {
		_, err := b.c.sendMessage(ctx, sendOptions{session: sessionID, message: message})
		return err
	})
}

// Kill uses the same daemon route as `ao session kill`.
func (b httpDashBackend) Kill(ctx context.Context, sessionID string) (killSessionResponse, error) {
	return b.c.postKillSession(ctx, sessionID)
}

// Spawn starts a worker the way `ao spawn --project <id> --name <name>
// --prompt <prompt>` does: the project's configured worker agent, an async
// start, and a wait until the start settles.
func (b httpDashBackend) Spawn(ctx context.Context, req dashSpawnRequest) (spawnedSession, error) {
	project, err := b.c.fetchProjectDetails(ctx, req.Project)
	if err != nil {
		return spawnedSession{}, err
	}
	harness := resolveSpawnHarness(req.Agent, "worker", project)
	res, err := b.c.submitSpawn(ctx, spawnRequest{
		ProjectID:           project.ID,
		ParentSessionID:     strings.TrimSpace(os.Getenv("AO_SESSION_ID")),
		TrackerProvider:     "github",
		Kind:                "worker",
		Harness:             harness,
		Model:               req.Model,
		Effort:              req.Effort,
		Prompt:              req.Prompt,
		DisplayName:         req.Name,
		DisplayNameExplicit: true,
		Async:               true,
	})
	return res.Session, err
}

// Watch follows GET /api/v1/events (the CDC stream the desktop app uses) and
// reconnects with backoff. The model polls on its own while disconnected, so
// a missing or restarting daemon never stalls the dashboard.
func (b httpDashBackend) Watch(ctx context.Context, project string, out chan<- dashStreamEvent) {
	backoff := time.Second
	for ctx.Err() == nil {
		started := time.Now()
		_ = b.streamOnce(ctx, project, out)
		if !dashEmit(ctx, out, dashStreamEvent{Connected: false}) {
			return
		}
		if time.Since(started) > 30*time.Second {
			backoff = time.Second
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, dashStreamMaxBackoff)
	}
}

func (b httpDashBackend) openStream(ctx context.Context, target string) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, http.NoBody) // #nosec G704 -- fixed loopback daemon URL.
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "text/event-stream")
	client := *b.c.deps.HTTPClient
	client.Timeout = 0          // a stream stays open; ctx ends it.
	resp, err := client.Do(req) // #nosec G704 -- fixed loopback daemon URL.
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		_ = resp.Body.Close()
		return nil, fmt.Errorf("event stream: HTTP %d", resp.StatusCode)
	}
	return resp.Body, nil
}

func (b httpDashBackend) streamOnce(ctx context.Context, project string, out chan<- dashStreamEvent) error {
	base, err := b.c.daemonBaseURL(ctx)
	if err != nil {
		return err
	}
	streamCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	body, err := b.openStream(streamCtx, base+"/api/v1/events?after=latest")
	if err != nil {
		return err
	}
	defer func() { _ = body.Close() }()
	if !dashEmit(ctx, out, dashStreamEvent{Connected: true}) {
		return ctx.Err()
	}
	go dashWatchListener(streamCtx, cancel, base)
	if b.prs != nil {
		b.prs.setLive(true)
		defer b.prs.setLive(false)
	}
	changes := &dashChanges{emit: func(sessions string) {
		// A full buffer already holds a pending change; dropping is coalescing.
		select {
		case out <- dashStreamEvent{Connected: true, Changed: true, Sessions: sessions}:
		default:
		}
	}}
	defer changes.stop()
	return readDashEvents(body, project, func(name, sessionID string) {
		if b.prs != nil && strings.HasPrefix(name, "pr_") {
			b.prs.forget(sessionID)
		}
		changes.add(sessionID)
	})
}

// dashListenerProbeInterval paces the listener probe. A var so tests can
// shorten it.
var dashListenerProbeInterval = 3 * time.Second

// dashWatchListener drops the stream once the daemon stops accepting new
// connections. A daemon shutting down closes its listener at once but keeps
// serving open streams until its graceful timeout, and while this stream stays
// open the daemon cannot exit: a desktop app replacing a dash-started daemon
// would wait for it. Two failed probes in a row end the stream; Watch then
// reconnects to whichever daemon is running next.
func dashWatchListener(ctx context.Context, cancel context.CancelFunc, base string) {
	client := &http.Client{Timeout: probeTimeout, Transport: &http.Transport{DisableKeepAlives: true}}
	ticker := time.NewTicker(dashListenerProbeInterval)
	defer ticker.Stop()
	failures := 0
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/healthz", http.NoBody) // #nosec G704 -- fixed loopback daemon URL.
		if err != nil {
			return
		}
		resp, err := client.Do(req) // #nosec G704 -- fixed loopback daemon URL.
		if err == nil {
			_ = resp.Body.Close()
			failures = 0
			continue
		}
		if ctx.Err() != nil {
			return
		}
		failures++
		if failures >= 2 {
			cancel()
			return
		}
	}
}

// readDashEvents parses an SSE body and calls changed for each data event that
// is relevant to project (all projects when empty). Cursor and heartbeat
// frames carry no change.
func readDashEvents(body io.Reader, project string, changed func(name, sessionID string)) error {
	reader := bufio.NewReader(body)
	var name, data string
	for {
		line, err := reader.ReadString('\n')
		line = strings.TrimRight(line, "\r\n")
		switch {
		case line == "":
			if name != "" && name != "heartbeat" && name != "cursor" {
				if sessionID, ok := dashEventInScope(data, project); ok {
					changed(name, sessionID)
				}
			}
			name, data = "", ""
		case strings.HasPrefix(line, "event:"):
			name = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
		case strings.HasPrefix(line, "data:"):
			data += strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
	}
}

// dashEventInScope reports whether a change concerns project (all projects when
// empty) and which session it names.
func dashEventInScope(data, project string) (sessionID string, ok bool) {
	var ev struct {
		ProjectID string `json:"projectId"`
		SessionID string `json:"sessionId"`
	}
	if err := json.Unmarshal([]byte(data), &ev); err != nil {
		return "", true
	}
	return ev.SessionID, project == "" || ev.ProjectID == "" || ev.ProjectID == project
}

func dashEmit(ctx context.Context, out chan<- dashStreamEvent, ev dashStreamEvent) bool {
	select {
	case out <- ev:
		return true
	case <-ctx.Done():
		return false
	}
}
