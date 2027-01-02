package cli

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

// dashNotification mirrors controllers.NotificationResponse.
type dashNotification struct {
	ID        string    `json:"id"`
	SessionID string    `json:"sessionId"`
	ProjectID string    `json:"projectId"`
	Type      string    `json:"type"`
	Title     string    `json:"title"`
	Body      string    `json:"body"`
	Status    string    `json:"status"`
	CreatedAt time.Time `json:"createdAt"`
	Target    struct {
		Kind      string `json:"kind"`
		SessionID string `json:"sessionId"`
	} `json:"target"`
}

type dashInboxPage struct {
	Items []dashNotification
	Next  string
}

func (b httpDashBackend) readInbox(ctx context.Context, status, cursor string, limit int) (page dashInboxPage, unread int, err error) {
	params := url.Values{"status": {status}, "limit": {strconv.Itoa(limit)}}
	if cursor != "" {
		params.Set("cursor", cursor)
	}
	var res struct {
		Notifications []dashNotification `json:"notifications"`
		NextCursor    string             `json:"nextCursor"`
		UnreadCount   int                `json:"unreadCount"`
	}
	err = b.c.getJSON(ctx, apiPath("notifications", params), &res)
	return dashInboxPage{Items: res.Notifications, Next: res.NextCursor}, res.UnreadCount, err
}

func (b httpDashBackend) Inbox(ctx context.Context, cursor string) (dashInboxPage, error) {
	page, _, err := b.readInbox(ctx, "all", cursor, dashPageSize)
	return page, err
}

func (b httpDashBackend) unreadCount(ctx context.Context) (int, error) {
	_, unread, err := b.readInbox(ctx, "unread", "", 1)
	return unread, err
}

func (b httpDashBackend) ReadNotifications(ctx context.Context, ids []string) error {
	err := b.c.postJSON(ctx, "notifications/read-all", map[string][]string{"ids": ids}, nil)
	b.forgetUnread()
	return err
}

// DismissNotification deletes one notification, or all of them for "".
func (b httpDashBackend) DismissNotification(ctx context.Context, id string) error {
	path := "notifications"
	if id != "" {
		path += "/" + url.PathEscape(id)
	}
	err := b.c.deleteJSON(ctx, path, nil)
	b.forgetUnread()
	return err
}

// dashInboxView is the open notifications view, read like the archive.
type dashInboxView struct {
	items    []dashNotification
	next     string
	loaded   bool
	loading  bool
	err      error
	cursor   int
	clearing bool
	read     int
}

type (
	dashInboxMsg struct {
		read   int
		cursor string
		page   dashInboxPage
		err    error
	}
	dashInboxDoneMsg struct {
		text string
		err  error
	}
)

func (m dashModel) beginInbox() (tea.Model, tea.Cmd) {
	m.inbox = dashInboxView{read: m.inbox.read}
	m.mode = modeInbox
	m.flash = ""
	cmd := m.fetchInbox("")
	return m, cmd
}

func (m *dashModel) fetchInbox(cursor string) tea.Cmd {
	m.inbox.read++
	m.inbox.loading = true
	backend, ctx, read := m.backend, m.ctx, m.inbox.read
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, dashFetchTimeout)
		defer cancel()
		page, err := backend.Inbox(ctx, cursor)
		return dashInboxMsg{read: read, cursor: cursor, page: page, err: err}
	}
}

// applyInbox shows a page and marks it seen, as opening the desktop app's
// notifications does. Rows keep their unread mark until the view closes.
func (m dashModel) applyInbox(msg dashInboxMsg) (tea.Model, tea.Cmd) {
	if msg.read != m.inbox.read {
		return m, nil
	}
	m.inbox.loading = false
	if m.mode != modeInbox {
		return m, nil
	}
	m.inbox.loaded, m.inbox.err = true, msg.err
	if msg.err != nil {
		return m, nil
	}
	if msg.cursor == "" {
		m.inbox.items = nil
	}
	m.inbox.items = append(slices.Clip(m.inbox.items), msg.page.Items...)
	m.inbox.next = msg.page.Next
	m.inbox.cursor = clampInt(m.inbox.cursor, 0, max(len(m.inbox.items)-1, 0))
	var unread []string
	for _, n := range msg.page.Items {
		if n.Status == "unread" {
			unread = append(unread, n.ID)
		}
	}
	if len(unread) == 0 {
		return m, nil
	}
	m.snap.Unread = max(m.snap.Unread-len(unread), 0)
	backend, ctx := m.backend, m.ctx
	return m, func() tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, dashFetchTimeout)
		defer cancel()
		if err := backend.ReadNotifications(ctx, unread); err != nil {
			return dashNoticeMsg{text: "Could not mark notifications as read: " + err.Error()}
		}
		return nil
	}
}

func (m dashModel) handleInboxKey(keyName string) (tea.Model, tea.Cmd) {
	if m.inbox.clearing {
		m.inbox.clearing = false
		if keyName != "y" && keyName != "Y" {
			m.setFlash("Nothing was changed", false)
			return m, nil
		}
		m.inbox.items, m.inbox.next, m.inbox.cursor = nil, "", 0
		return m.dismiss("", "Cleared all notifications")
	}
	m.flash = ""
	to := m.inbox.cursor
	switch keyName {
	case "esc", "q", "i":
		m.mode = modeBrowse
		m.inbox.items = nil
		return m, nil
	case "j", "down":
		to++
	case "k", "up":
		to--
	case "pgdown", "ctrl+f":
		to += max(m.mainHeight()/4, 1)
	case "pgup", "ctrl+b":
		to -= max(m.mainHeight()/4, 1)
	case "g", "home":
		to = 0
	case "G", "end":
		to = len(m.inbox.items)
	case "r":
		cmd := m.fetchInbox("")
		return m, cmd
	case "X":
		m.inbox.clearing = len(m.inbox.items) > 0
		return m, nil
	case "x":
		if m.inbox.cursor < len(m.inbox.items) {
			id := m.inbox.items[m.inbox.cursor].ID
			m.inbox.items = slices.Delete(slices.Clone(m.inbox.items), m.inbox.cursor, m.inbox.cursor+1)
			m.inbox.cursor = clampInt(m.inbox.cursor, 0, max(len(m.inbox.items)-1, 0))
			return m.dismiss(id, "")
		}
	case "enter", "o":
		if m.inbox.cursor < len(m.inbox.items) {
			n := m.inbox.items[m.inbox.cursor]
			id := n.Target.SessionID
			if id == "" {
				id = n.SessionID
			}
			if id == "" {
				m.setFlash("This notification has no session to open", false)
				return m, nil
			}
			if n.Target.Kind == "pr" && keyName == "enter" {
				return m.beginGit(id)
			}
			return m.openChat(id)
		}
	}
	m.inbox.cursor = clampInt(to, 0, max(len(m.inbox.items)-1, 0))
	if m.inbox.next != "" && !m.inbox.loading && m.inbox.cursor >= len(m.inbox.items)-5 {
		cmd := m.fetchInbox(m.inbox.next)
		return m, cmd
	}
	return m, nil
}

func (m dashModel) dismiss(id, text string) (tea.Model, tea.Cmd) {
	backend, ctx := m.backend, m.ctx
	return m, func() tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, commandTimeout)
		defer cancel()
		return dashInboxDoneMsg{text: text, err: backend.DismissNotification(ctx, id)}
	}
}

func (m dashModel) applyInboxDone(msg dashInboxDoneMsg) (tea.Model, tea.Cmd) {
	if msg.err == nil {
		if msg.text != "" {
			m.setFlash(msg.text, false)
			m.snap.Unread = 0
		}
		return m, nil
	}
	m.setFlash(msg.err.Error(), true)
	if m.mode != modeInbox {
		return m, nil
	}
	cmd := m.fetchInbox("")
	return m, cmd
}

func dashNotificationStyle(kind string) lipgloss.Style {
	switch kind {
	case "needs_input", "review_changes_requested":
		return lipgloss.NewStyle().Foreground(dashColorNeedsYou)
	case "ready_to_merge":
		return lipgloss.NewStyle().Foreground(dashColorReady)
	case "pr_merged":
		return lipgloss.NewStyle().Foreground(dashColorMerged)
	case "pr_closed_unmerged":
		return lipgloss.NewStyle().Foreground(dashColorFailure)
	}
	return dashMuted
}

func (m dashModel) renderInbox(w, h int) []string {
	lines := []string{dashBold.Render(fitText("Notifications", w)), ""}
	switch {
	case m.inbox.clearing:
		return append(lines, dashBold.Render("Clear all notifications?"), "", "They are removed here and in the desktop app.")
	case m.inbox.err != nil && len(m.inbox.items) == 0:
		return append(lines, dashErrorBlock("Could not read notifications: "+m.inbox.err.Error(), w)...)
	case !m.inbox.loaded:
		return append(lines, dashMuted.Render("Loading…"))
	case len(m.inbox.items) == 0:
		return append(lines, dashMuted.Render("Nothing new."))
	}
	const rowLines = 2
	rows := max((h-len(lines)-1)/rowLines, 1)
	start := clampInt(m.inbox.cursor-rows+1, 0, max(len(m.inbox.items)-rows, 0))
	for i, n := range m.inbox.items[start:min(start+rows, len(m.inbox.items))] {
		cursor, style, quiet := "  ", dashPlain, dashMuted
		mark := dashNotificationStyle(n.Type)
		if start+i == m.inbox.cursor {
			cursor, style = "› ", dashBold.Background(dashColorSelected)
			quiet, mark = dashMuted.Background(dashColorSelected), mark.Background(dashColorSelected)
		}
		dot := "  "
		if n.Status == "unread" {
			dot = "● "
		}
		age := strings.TrimSuffix(sessionAge(m.now(), n.CreatedAt), " ago")
		lines = append(lines,
			style.Render(cursor)+mark.Render(dot)+style.Render(fitText(dashClean(n.Title), max(w-13, 1)))+quiet.Render(" "+fitText(age, 8)),
			dashMuted.Render(fitText("    "+dashClean(n.Body), w)))
	}
	note := ""
	switch {
	case m.inbox.loading:
		note = "Loading…"
	case m.inbox.err != nil:
		note = "Could not read more: " + dashClean(m.inbox.err.Error())
	case m.inbox.next != "":
		note = fmt.Sprintf("%d shown, more below", len(m.inbox.items))
	}
	return append(lines, dashMuted.Render(fitText(note, w)))
}
