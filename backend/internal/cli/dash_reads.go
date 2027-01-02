package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// dashProjectsTTL and dashUnreadTTL space out reads that no change event
	// announces.
	dashProjectsTTL = 10 * time.Second
	dashUnreadTTL   = 15 * time.Second
	// dashStreamGap is the least time between two change signals.
	dashStreamGap = 500 * time.Millisecond
)

// dashListCache keeps what a refresh read last, so one that finds nothing new
// costs the daemon and the dashboard next to nothing.
type dashListCache struct {
	mu         sync.Mutex
	path, tag  string
	sessions   dashSessionListResponse
	projects   projectListResult
	projectsAt time.Time
	unread     int
	unreadAt   time.Time
	// stale and recount ask the next refresh for a full read. They are apart
	// from mu, which a read holds while it waits for the daemon.
	stale, recount atomic.Bool
}

// Forget makes the next refresh read everything again.
func (b httpDashBackend) Forget() {
	if b.lists != nil {
		b.lists.stale.Store(true)
	}
}

// forgetUnread makes the next refresh count the unread notifications again.
func (b httpDashBackend) forgetUnread() {
	if b.lists != nil {
		b.lists.recount.Store(true)
	}
}

// readLists reads the projects, sessions and unread count a refresh shows.
func (b httpDashBackend) readLists(ctx context.Context, project string) (projectListResult, dashSessionListResponse, int, error) {
	lists := b.lists
	if lists == nil {
		lists = &dashListCache{}
	}
	lists.mu.Lock()
	defer lists.mu.Unlock()
	if lists.stale.Swap(false) {
		lists.tag, lists.projectsAt, lists.unreadAt = "", time.Time{}, time.Time{}
		if b.prs != nil {
			b.prs.forget("")
		}
	}
	if lists.recount.Swap(false) {
		lists.unreadAt = time.Time{}
	}
	now := b.c.deps.Now()
	readProjects := func() error {
		var projects projectListResult
		if err := b.c.getJSON(ctx, "projects", &projects); err != nil {
			return err
		}
		lists.projects, lists.projectsAt = projects, now
		return nil
	}
	fresh := lists.projectsAt.IsZero() || now.Sub(lists.projectsAt) >= dashProjectsTTL
	if fresh {
		if err := readProjects(); err != nil {
			return projectListResult{}, dashSessionListResponse{}, 0, err
		}
	}

	params := url.Values{"active": {"true"}}
	if project != "" {
		params.Set("project", project)
	}
	path := apiPath("sessions", params)
	if path != lists.path {
		lists.path, lists.tag = path, ""
	}
	var list dashSessionListResponse
	tag, changed, err := b.getTagged(ctx, path, lists.tag, &list)
	if err != nil {
		return projectListResult{}, dashSessionListResponse{}, 0, err
	}
	if changed {
		lists.sessions, lists.tag = list, tag
	}
	if !fresh && lists.hasNewProject() {
		if err := readProjects(); err != nil {
			return projectListResult{}, dashSessionListResponse{}, 0, err
		}
	}
	if b.lists != nil && (lists.unreadAt.IsZero() || now.Sub(lists.unreadAt) >= dashUnreadTTL) {
		if n, err := b.unreadCount(ctx); err == nil {
			lists.unread = n
		}
		lists.unreadAt = now
	}
	return lists.projects, lists.sessions, lists.unread, nil
}

func (l *dashListCache) hasNewProject() bool {
	known := make(map[string]bool, len(l.projects.Projects)+1)
	known[""] = true
	for _, p := range l.projects.Projects {
		known[p.ID] = true
	}
	for _, s := range l.sessions.Sessions {
		if !known[s.ProjectID] {
			return true
		}
	}
	return false
}

// getTagged is getJSON for a route with an ETag: an answer the caller already
// holds under tag comes back as not changed, without its body.
func (b httpDashBackend) getTagged(ctx context.Context, path, tag string, out any) (newTag string, changed bool, err error) {
	headers := map[string]string{}
	if tag != "" {
		headers["If-None-Match"] = tag
	}
	resp, err := b.c.sendToDaemon(ctx, http.MethodGet, "/api/v1/"+path, &daemonBody{}, headers, commandTimeout)
	if err != nil {
		return "", false, err
	}
	resp.Body = daemonResponseBody{ReadCloser: resp.Body}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusNotModified {
		return tag, false, nil
	}
	if resp.StatusCode != http.StatusOK {
		var e apiError
		_ = json.NewDecoder(resp.Body).Decode(&e)
		return "", false, apiResponseError{StatusCode: resp.StatusCode, ErrorBody: e}
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return "", false, fmt.Errorf("decode response: %w", err)
	}
	return resp.Header.Get("ETag"), true, nil
}

// dashChanges merges a burst of change events: the first is passed on at once,
// the rest together every dashStreamGap.
type dashChanges struct {
	mu      sync.Mutex
	last    time.Time
	waiting *time.Timer
	ids     []string
	unnamed bool
	emit    func(sessions string)
}

func (c *dashChanges) add(sessionID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	switch {
	case sessionID == "":
		c.unnamed = true
	case !dashNames(strings.Join(c.ids, " "), sessionID):
		c.ids = append(c.ids, sessionID)
	}
	if c.waiting != nil {
		return
	}
	if wait := dashStreamGap - time.Since(c.last); wait > 0 {
		c.waiting = time.AfterFunc(wait, func() {
			c.mu.Lock()
			defer c.mu.Unlock()
			if c.waiting != nil {
				c.flush()
			}
		})
		return
	}
	c.flush()
}

func (c *dashChanges) flush() {
	names := strings.Join(c.ids, " ")
	if c.unnamed {
		names = ""
	}
	c.ids, c.unnamed, c.waiting, c.last = nil, false, nil, time.Now()
	c.emit(names)
}

func (c *dashChanges) stop() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.waiting != nil {
		c.waiting.Stop()
		c.waiting = nil
	}
}

// dashNames reports whether a space separated list of session ids has id.
func dashNames(sessions, id string) bool {
	for name := range strings.FieldsSeq(sessions) {
		if name == id {
			return true
		}
	}
	return false
}
