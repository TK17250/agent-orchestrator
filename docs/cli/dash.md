# `ao dash`

`ao dash` opens an interactive terminal dashboard. It is the terminal
counterpart of the desktop app's project sidebar and session board, and like
every other command it is a thin client over the loopback daemon API: it reads
the same session read model the desktop app renders. When no daemon is
running it starts one, and stops it again on quit (see
[Daemon lifecycle](#daemon-lifecycle)). Its only files are under
`<data dir>/dash/`.

```bash
ao dash                 # every registered project
ao dash --project web   # one project only (-p also works)
ao dash --keep-daemon   # leave a daemon dash starts running after quitting
```

The dashboard needs an interactive terminal on both stdin and stdout. When
either is a pipe or a file, it exits 1 and suggests `ao status` or
`ao session ls` for plain or scripted output. There is no `--json` mode; use
`ao session ls --json` for that.

With the dashboard you can do the everyday desktop-app work without the
desktop app: add a project (create a new one, open an existing folder, or
clone from Git), chat with a project's orchestrator, start a new chat in a
project or standalone, chat with any session and answer what it asks, read its
changes, bring archived sessions back, and change settings.

## Layout

```
All projects                                      5 sessions   1 working   2 need you   ● Live
────────────────────────┬─────────────────────────────────────────────────────────────────────
Projects                │    Session             Agent        Status           …
› All projects        5 │
  ▸ API               2 │ API  2
  ▾ Web app           3 │ ›▲ Pick a queue        claude-code  Needs input      …
    ◐ Fix login redire… │  ▲ Migrate schema      codex        CI failing       …
    ◆ Add rate limiter  │
                        │ Web app  3
                        │    Orchestrator        claude-code  Idle             …
                        │  ◐ Fix login redirect  codex        Working          …
                        │  ◆ Add rate limiter    claude-code  Awaiting review  …
────────────────────────┴─────────────────────────────────────────────────────────────────────
enter open   o chat   b board   v orchestrator   p git   n new worker   / filter   ? help
```

- **Header:** the scope, how many sessions there are, are working and need you,
  how many notifications are new, and the connection: `● Live` while the change stream is attached,
  `○ Polling` while it is not, `● Daemon not reachable` when the daemon is
  down. A narrow terminal drops counts from the left and keeps the connection.
- **Footer:** the current screen's main keys. Those that do not fit are left
  out whole; `?` lists them all, and says who owns the daemon.
- **Projects sidebar:** a compact directory, as in the desktop app. Choosing a
  project scopes the session list to it. `space` shows or hides a project's
  workers under it, newest first, each with its status glyph; `enter` on a
  worker opens its chat. Which projects are open is remembered. The sidebar
  collapses below 60 columns.
- **Sessions:** grouped by project. Within a project the orchestrator leads
  and workers follow newest first. The order never depends on status, so rows
  do not jump when a session changes state. Columns are session name, agent,
  status, branch, PR, CI, review and last update; only the status is coloured.
  Narrow terminals drop branch, agent, review, update and CI, in that order.
- **Board** (`b` switches, and the choice is remembered): the desktop app's
  board in place of the list. See [Board](#board).
- **Orchestrator overview** (`v`, or `enter` on an orchestrator): what an
  orchestrator is doing. See [Orchestrator overview](#orchestrator-overview).
- **Details** (`enter` on a worker): status and board lane, each pull request
  with its state, CI, review decision, unresolved threads and link, then the
  session id, project, agent and model, branch with commit and push state,
  issue, activity and age, the session's five newest worker reports, and its three most
  recent turns. `enter` again opens the session's chat.
- **Chat** (`o`, or `enter` in details): the session's conversation, as in
  the desktop chat pane: your messages, the agent's replies (with `…` while
  they stream), messages from orchestrators and automations under their
  sender's name, and one line per agent activity (commands run, files
  edited, tool calls, approvals), with failures in red. A composer sits at the
  bottom. See [Chat](#chat).

### Board

The lanes are the desktop board's: Building, Validating, In review and Ready,
from the daemon's `kanbanColumn`. Cards that need a person come first in their
lane, then the most recently updated. A card shows the task, its status and last
update, then dimmed its agent, branch, issue and pull requests with their open
review comments. When a session's pull requests stand differently, the
status counts them ("2 awaiting review", with "1 merged" under it). As on the desktop,
orchestrators, bots' sessions and archived sessions have no card.

Each card is a box, and a line divides the lanes. The selected card has a heavy
edge. A lane taller than the window shows whole cards around the selected one
and counts the others above and below.

The arrow keys (or `h` `j` `k` `l`) move between cards and lanes, and left of
the first lane is the sidebar. Every action works on the selected card. A lane
needs 24 columns; a narrower terminal shows the lanes that fit, with a line
counting the hidden ones, and follows the selection.

### Orchestrator overview

Titled "<project> orchestrator" in its own colour:

- what it is doing now, or that it waits for your answer;
- its pending questions and approvals;
- its project's workers, grouped as in the desktop app: Needs you (with the
  reason), Working, In review, Ready to merge, Idle and Done;
- the project's six newest worker reports, and its last message.

`o` opens its chat, and `esc` there comes back. `j` / `k` and `enter` open a
worker, `pgup` / `pgdn` or the wheel scroll, and `ctrl+o` goes to the next
project's orchestrator. Workers another running orchestrator started are left
out.

### Status vocabulary

The status text is the daemon's `displayStatus`, the same phrase the desktop
board prints (for example "Needs input", "CI failing", "Awaiting review",
"Mergeable"). The details view adds the board lane: Building, Validating, In
review, or Ready. The dashboard never derives status of its own.

A row that is not quiet has one status glyph, chosen the way the desktop sidebar chooses its
row indicator. Every glyph has its own shape as well as its colour:

| Glyph | Meaning |
| --- | --- |
| `◐` blue | The agent is working (or the session is starting). |
| `▲` red | Needs you: waiting for input, blocked, CI failing, merge conflicts, or changes requested. |
| `◆` amber | In review and the next turn is a person's, or AO's review failed. |
| `✓` green | Ready: mergeable or approved. Purple when merged. |
| none | Nothing needed: idle, draft, or AO's own review loop. |

## Keys

| Key | Action |
| --- | --- |
| `j` / `k`, `↓` / `↑` | Move in the focused pane |
| `g` / `G` | First / last |
| `tab`, `h` / `l` | Switch between the projects and sessions panes |
| `enter` | Open session details; on a project, chat with its orchestrator; on a worker in the sidebar, chat with it |
| `b` | Switch between the list and the [board](#board) |
| `v` | [Orchestrator overview](#orchestrator-overview) of the project |
| `space` | Show or hide a project's workers in the sidebar |
| `O` | Chat with the project's orchestrator |
| `esc` | Close details, or clear the filter |
| `/` | Filter sessions by name, id, branch, agent, status, or PR number (`#42`) |
| `p` | Commit, push and pull requests for the selected session (see [Git and pull requests](#git-and-pull-requests)); `ctrl+g` in a chat |
| `d` | [Changed files](#changed-files) of the selected session; also in the git view |
| `i` | [Notifications](#notifications) |
| `A` | [Archived sessions](#archived-sessions) |
| `m` | Send a message to the selected session |
| `x` | Kill the selected session (asks first) |
| `n` | Start a new worker (see [New worker](#new-worker)) |
| `c` | Start a new chat (see [New chat](#new-chat)) |
| `o` | Chat with the selected session (`enter` in details does the same) |
| `a` | Add a project (see [Add project](#add-project)) |
| `s` | Settings (see [Settings](#settings)); on a project in the sidebar, that project's |
| `t` | Pick a color theme (see [Themes](#themes)) |
| `r` | Refresh now |
| `?` | Show or hide help |
| `q`, `ctrl+c` | Quit |

In details, `j` / `k` move to the next or previous session and keep details
open.

## Actions

Actions call the same daemon routes and shared CLI code as their commands:

| Action | Equivalent command | Route |
| --- | --- | --- |
| `m` send a message (`enter` sends, `ctrl+j` adds a newline) | `ao send --session <id> --message <text>` | `POST /api/v1/sessions/{id}/send` |
| `x` kill, after a `y` confirmation | `ao session kill <id>` | `POST /api/v1/sessions/{id}/kill` |
| `n` new worker with a task name and an optional prompt | `ao spawn --project <id> --name <name> --prompt <prompt> [--agent <agent> --model <model>]` | `POST /api/v1/sessions`, then `GET /api/v1/sessions/{id}` until the start settles |
| `a` add project: create new | `ao project add` after creating the folder | `POST /api/v1/projects/initialize` (`create: true`), `POST /api/v1/projects`, `POST /api/v1/orchestrators` |
| `a` add project: open existing folder | `ao project add --path <dir>` | `POST /api/v1/projects` (after `POST /api/v1/projects/initialize` if you agree to initialize Git), `POST /api/v1/orchestrators` |
| `a` add project: clone from Git | none | `POST /api/v1/projects/clone`, `POST /api/v1/orchestrators` |
| `c` new chat in a project | `ao task start --worker <message>` | `POST /api/v1/orchestrators/delegate` |
| `c` new standalone chat | `ao spawn --standalone --agent <agent> --prompt <message>` | `POST /api/v1/sessions` (no project) |
| `O` start a missing orchestrator | `ao orchestrator` | `POST /api/v1/orchestrators` |
| `p` git steps (commit, push, create PR, sync, resolve conflicts) | none | `POST /api/v1/sessions/{id}/send` |
| `p` merge, or add to the merge queue, after a `y` confirmation | `ao pr merge` | `GET /api/v1/prs/{n}/stack`, `POST /api/v1/prs/{n}/merge` |
| `p` remove from the merge queue | none | `POST /api/v1/prs/{n}/dequeue` |
| `p` ready, draft, close (after a `y` confirmation), reopen | none | `POST /api/v1/prs/{n}/state` |
| chat: send a message | none | `POST /api/v1/sessions/{id}/conversation/messages` |
| chat: answer an approval or a question | `ao session answer <id>` | `POST /api/v1/sessions/{id}/conversation/approvals/{requestId}/resolve`, `POST /api/v1/sessions/{id}/conversation/inputs/{requestId}/resolve` |
| chat: `ctrl+x` stop the turn | `ao session interrupt <id>` | `POST /api/v1/sessions/{id}/stop-turn` |
| `A` restore, after a `y` confirmation | `ao session restore <id>` | `POST /api/v1/sessions/{id}/restore` |
| `A` delete, after a `y` confirmation | `ao session delete <id> --cleanup` | `DELETE /api/v1/sessions/{id}?cleanup=true&keepArtifacts=true` |
| `i` mark seen, dismiss, clear all | none | `POST /api/v1/notifications/read-all`, `DELETE /api/v1/notifications/{id}`, `DELETE /api/v1/notifications` |
| chat: send to a terminal session | `ao send --session <id> --message <text>` | `POST /api/v1/sessions/{id}/send` |

A new worker goes to the project selected in the sidebar, else the selected
session's project, else the only project in view. A kill keeps a worktree that has uncommitted
changes, as `ao session kill` does, and the result line says so.

### New worker

`n` asks for a task name and an optional prompt. `tab` goes on to **Agent**,
**Model** and **Effort**, which start at the project's defaults. `←` / `→` step
through the choices and a letter jumps to the next one that starts with it.
Agents are the installed ones; an agent's models are read when you reach
**Model**, and effort levels are those of the chosen model. `enter` in any field
after the name starts the worker.

### Changed files

`d` lists the files the session changed against its base branch, with lines
added and removed; `tab` switches to uncommitted changes only. `enter` opens a
file's diff, `j` / `k` and `pgup` / `pgdn` scroll it, and `h` / `l` go to the
file before or after. It only reads. The list and a diff are read when opened
and on `r`, never in the background.

### Archived sessions

`A` lists the terminated sessions of the project in the sidebar, or of every
project, the most recently updated first. `enter` reads a session's chat, `u`
restores it and `x` deletes it with its history and worktree; both ask first. A
worktree with uncommitted changes is never forced: the session is then not
deleted. Artifact files are kept.

### Notifications

`i` lists the daemon's notifications, the newest first. Opening the list marks
what it shows as seen, as in the desktop app. `enter` opens the session's chat,
or its git view for a pull request; `x` dismisses one and `X`, after a `y`
confirmation, all of them.

### Add project

`a` opens the add-project form. `←` / `→` on **Source** picks one of the
desktop app's three sources; `tab` moves between fields and `enter` on the
last one adds the project:

- **Create new project:** a folder that must not exist yet. The daemon makes
  it, runs `git init` and a first commit, and registers it.
- **Open existing folder:** registers the folder. If it is not a Git
  repository, or has no commit yet, the dashboard asks before anything
  happens; `y` lets the daemon initialize Git there and make the first
  commit, any other key leaves the folder untouched. A folder that is already
  a project (under any spelling of its path) is opened instead of added
  twice.
- **Clone from Git:** a Git URL and the parent folder to clone into.

Paths may start with `~`. Once the project is registered the dashboard starts
its orchestrator, as the desktop app does, and selects the project in the
sidebar. If the orchestrator does not start, the project stays registered and
the error is shown; adding the same folder again with **Open existing folder**
retries the orchestrator without registering the project twice.

### New chat

`c` opens the new-chat form on its **Message** field. **Project** defaults to
the project selected in the sidebar (else the selected session's, else the
only one) and `←` / `→` cycles through the projects and **Standalone (no
project)**. **Agent** is optional in a project, where it defaults to the
project's worker agent, and required for a standalone chat, where it starts
filled in with the agent of your newest session. `enter` on the message
starts the chat and opens it.

A chat in a project is the desktop's new task: one worker, named from the
message. A standalone chat is a projectless worker in an Orchestrator-managed
folder.

### Chat

#### The orchestrator

`enter` on a project in the sidebar, or `O` anywhere on the board, opens the
chat with that project's orchestrator (`O` uses the project selected in the
sidebar, else the selected session's). If none is running, the dashboard
starts it first. In any chat, `ctrl+o` goes to that session's orchestrator, and
from an orchestrator to the next project's. Text you have not sent stays with
its chat. Turn off **Open orchestrator with enter** in Settings to make `enter`
on a project go to its sessions instead.

#### Reading and sending

The chat view reads the newest 120 rows of the session's conversation. It
starts at the newest message. `enter` sends, `ctrl+j` adds a newline, and `esc` returns to
the board on that session.

Scroll with the mouse wheel or trackpad, or:

| Key | Scrolls |
| --- | --- |
| `pgup` / `pgdn`, `ctrl+b` / `ctrl+f` | Half a page |
| `shift+↑` / `shift+↓` | One line; plain `↑` / `↓` too while the message box is empty |
| `ctrl+home` / `ctrl+end` | To the top or bottom; plain `home` / `end` too while the message box is empty |

`Top`, `Up`, `Down` and `Bottom` under the transcript do the same when clicked. While you are scrolled up, new replies do not move what you are reading;
the same line counts them instead. Scrolling to the bottom, or sending, follows the
chat again.

The chat takes the mouse for this, so selecting text needs your terminal's
bypass key: Option in iTerm2, Fn in Terminal, Shift in most others. Turn off
**Mouse in chat** in Settings to leave the mouse to the terminal.

Your message shows at once as `You (sending…)` until the transcript has it.
A message that could not be sent goes back into the composer with the error.
While the agent is working the view refreshes every 2 seconds, otherwise soon
after it changes and at least every 10 seconds (every second and every 5
seconds with [resource saving](#resource-use) off).

A session that runs in a terminal (TUI mode) has no live transcript. Its chat
view says so and shows its 10 most recent turns, and what you send is typed into
its terminal the way `ao send` does. While its agent works, the open turn is read
from the terminal itself: messages, tool steps, partial text and any question
appear under the finished turns, at most twice a second. Without the agent's
message box and status rows, it is the text on the agent's screen, so long tool
output is as shortened as it is there. When the turn ends, the saved reply
replaces it. Scrolled up, the lines on screen stay as they are until you return
to the bottom.

The dashboard only watches that terminal and never types into it this way. If
the desktop app has it open, the desktop app's size is kept; otherwise the
terminal takes the width of the chat.

Sending to a session whose agent has exited starts the agent again first, then
delivers the message. A message that could not be sent stays in the box with the
reason above it. The chat also shows why a turn failed (a usage limit, a signed
out agent) and why an agent could not start.

#### Answering and stopping

When the agent needs an approval or asks a question, a panel above the message
box shows it in full. `tab` moves into the panel, `↑` / `↓` choose and `enter`
answers; `esc` goes back to your message. The panel never takes the keyboard by
itself, so an `enter` meant for a message cannot approve anything. In a question
with several answers `space` ticks each one, and a question may also take your
own words. Questions asked together are sent together after the last one. What a
session's subagent asks shows here too.

`ctrl+x` stops the agent's turn.

### Git and pull requests

`p` opens the selected session's branch: uncommitted files, commits, whether
they are pushed, and each pull request. The actions offered, and when, are the
desktop app's:

- **Git steps** ask the session's agent, with the same instructions the desktop
  app sends: Commit & push, Commit, Push, Create PR, Create draft PR, Sync with
  remote, and Resolve conflicts. Only the steps that fit the branch are listed.
  The agent runs git, so an exited agent is started first and its chat (`o`)
  shows the work. Further git steps wait until the requested one shows on the
  branch, or the agent stops without finishing it.
- **Pull request actions** go through the daemon to the provider: merge
  (squash, merge commit or rebase), add to or remove from the merge queue,
  convert to draft, ready for review, close and reopen. Merging and closing
  ask first. A pull request that cannot merge yet says why.

The view reads the branch when it opens, when the daemon sees the worktree
change, every 15 seconds, and every 3 seconds while a git step runs. Nothing is
read while it is closed. Orchestrators have no git steps.

## Settings

`s` opens settings. The list on the left has the desktop app's pages and then
one page per project; `tab` moves between the list and the page, and `[` / `]`
step through pages. `enter` switches a setting, opens a list of choices, or
edits text. Text with several lines saves with `ctrl+s`. Changes go to the
daemon at once, so the desktop app shows them too, and the dashboard says so if
the daemon kept a different value.

| Page | Settings | Route |
| --- | --- | --- |
| General | Default session interface, archive on merge, deleting archived sessions, sharing skills, attribution, canvas, bots, Orchestrator V2; and the dashboard's own theme, navigation and resource settings | `PATCH /api/v1/settings/*` |
| Agents | Moving accounts at a usage limit, moving sessions to new versions, Claude Code's default permissions and Claude in Chrome, and which agents are installed and signed in | `PATCH /api/v1/settings/*`, `GET /api/v1/agents/readiness` |
| Notifications | Orchestrator questions and routines | `PATCH /api/v1/settings/orchestrator-notifications` |
| Computer use | Letting agents use this computer | `PATCH /api/v1/settings/computer-use` |
| Mobile | Connect mobile (asks first, since it opens a network listener), keep awake, browser control, device credentials, Tailscale, secure pairing | `POST /api/v1/mobile/*` |
| More | Where to find what is not here: another `ao` command, or the desktop app | none |
| A project | Name, default branch, session prefix, worker / orchestrator / reviewer agents with model, effort and approval, pull request behavior, issue intake (where enabled), browser, instructions, setup and cleanup steps, environment variables | `PUT /api/v1/projects/{id}/config`, `PUT /api/v1/projects/{id}` for the name |

A project edit changes one field of the saved config and is retried on a fresh
read if something else changed it meanwhile. A value the text editor could not
keep exactly, such as instructions with tabs, is not opened for editing.

Settings the desktop app keeps in its own window cannot be changed from here:
language, window and composer options, sounds, browser profiles, and analytics.

The dashboard's own settings are in `<data dir>/dash/prefs.json`.

### Themes

`t` opens the theme list: the desktop app's 20 themes, plus **Terminal**, the
default, which keeps your terminal's own background and text colors. Moving
through the list previews each theme; `enter` keeps it and `esc` goes back.
**Theme** in Settings chooses Light, Dark or System, which follows your
terminal's background. A theme sets the terminal's background and text colors
while the dashboard is open and resets them on exit. The choice is separate from
the desktop app's.

## Live updates

The dashboard follows `GET /api/v1/events?after=latest`, the change stream the
desktop app uses. A burst of changes is coalesced into one refresh, spaced
further apart while agents work (see [Resource use](#resource-use)). While the
stream is attached the dashboard also refreshes every 30 seconds as a safety
net; while it is down, or the daemon is unreachable, it polls every 3 seconds
and reconnects to the stream with backoff.

If the daemon stops while the dashboard is open, the last data stays on
screen under a banner that points at `ao start`, actions are refused, and the
dashboard recovers on its own when a daemon returns.

While the stream is attached, the dashboard also checks every 3 seconds that
the daemon still accepts new connections. A daemon that is shutting down
closes its listener at once but keeps serving open streams until its graceful
timeout, so an open stream would hold it up. When two checks fail in a row the
dashboard drops the stream and reconnects to whichever daemon runs next.

### Resource use

Working agents publish many changes a second. While any session is working, the
dashboard leaves the CPU to them (**Save resources** in Settings: While agents
work, Always, or Never):

| State | Board refresh after a change |
| --- | --- |
| Board or settings on screen | at most every 3 seconds |
| A chat on screen | at most every 10 seconds; the chat itself reads on its own schedule |
| A working terminal session's chat on screen | its terminal is followed over one socket, closed when you leave the chat or the turn ends; redrawn at most twice a second |
| Orchestrator overview on screen | at most every 6 seconds for its chat and reports; nothing while it is closed |
| Terminal in the background, where the terminal reports focus | at most every 15 seconds; returning refreshes at once |

It also redraws only when something visible changed, draws only the rows and
cards on screen, and between reads sleeps until the next one is due. An
unchanged session list is not sent again (`If-None-Match`). Projects are read at
most every 10 seconds and the count of new notifications at most every 15, and
only when the board refreshes. A pull request's CI and review details are read
again when the change stream says they changed, when its facts change, or after 5
minutes (25 seconds without the stream). `r` reads everything again.

**Sleep idle chat agents** goes further and stops the agent process of a worker
chat that sits idle; it starts again with the next message. The daemon forgets
this when it restarts, so the dashboard turns it on again when it connects. The
desktop app sets the same switch from its Developer mode when it starts, so the
last one to set it wins.

## Daemon lifecycle

### Starting

`ao dash` checks the daemon the same way `ao status` does, from `running.json`
and the daemon's `/healthz` and `/readyz`:

| Found | What dash does |
| --- | --- |
| A ready daemon | Uses it. |
| A live daemon that is not ready yet (another client is starting it) | Waits for it; never starts a second one. |
| No daemon, or a run file for a dead process | Starts one. |

To start one it runs the hidden `ao daemon` command of the same binary,
detached from the terminal in its own session, so closing the terminal does
not stop it. Its output goes to `<data dir>/dash/daemon.log`, replaced on each
start. It prints `Starting the Orchestrator daemon…`, waits up to 90 seconds for
the daemon to report ready, then opens the dashboard. `AO_DATA_DIR`,
`AO_RUN_FILE` and `AO_PORT` are honored like everywhere else.

Claude Code chats need a runtime that ships in the desktop app. When there is
none beside the `ao` binary and `AO_ACP_RUNTIME_DIR` is unset, dash points the
daemon at the installed app's copy. Without the app it says so, and new Claude
Code sessions open in a terminal instead.

The daemon is started without the desktop app's supervision variables
(`AO_OWNER`, `AO_APP_RUN_ID`, the browser runtime handshake) and without
session-scoped ones (`AO_SESSION_ID`, `AO_PROJECT_ID` and similar), which are
set when dash runs inside an AO session terminal. Without them the daemon
records itself as a headless daemon with its own app run id. dash records
which daemon it started (pid, start time, app run id) in
`<data dir>/dash/daemon.json`.

Starting and stopping are serialized across dash processes with a lock under
`<data dir>/dash/start/`, so two dashes opened at the same moment start one
daemon, not two.

### Leases

Every running dash holds a lease, an OS file lock under
`<data dir>/dash/leases/`. The kernel drops the lock when the process exits,
however it exits (crash and `kill -9` included), so a lease whose lock can be
taken belongs to a dash that is gone. Such stale leases are ignored and
removed. On a filesystem without file locks, a lease counts while the pid it
records is alive.

### Quitting

On `q`, `ctrl+c`, SIGTERM, SIGINT, or SIGHUP (the terminal closing), dash
stops the daemon only when all of these hold:

1. `--keep-daemon` was not given, and you did not choose to keep it.
2. The running daemon is exactly the one an `ao dash` started: same pid, start
   time and app run id, and no desktop owner tag in `running.json`.
3. No other `ao dash` holds a lease.
4. No session is mid-turn, unless you confirmed stopping anyway.

A daemon that was already running when dash opened is never stopped. When two
dashes share a daemon that a dash started, the first to quit leaves it
running and the last one stops it. dash uses the same graceful shutdown as
`ao stop` (`POST /shutdown`, then waits for the daemon to exit) and closes its
own change stream first so the daemon is not held open.

When it leaves a daemon it started running, dash says why, for example
`Left the Orchestrator daemon running: 1 other ao dash is still using it.`

### Sessions mid-turn

A session is mid-turn when it is not terminated and its status is `working`,
`no_signal` or `needs_input`. This is the same rule the desktop app uses before
a restart to update. Stopping the daemon affects these sessions as follows:

| Session | What a daemon stop does |
| --- | --- |
| Terminal (TUI) session | The agent keeps running in its detached pty-host. AO records nothing for it (activity, reports, PR changes) until a daemon starts again, then the new daemon re-adopts it. |
| Chat session with a persistent provider host (`chatProviderPreserved`) | The host keeps the agent connection and any in-flight turn, and replays its output to the next daemon. Counted like a terminal session. |
| Other Chat sessions | The agent process stops with the daemon and its in-flight turn is lost. The session itself remains and can be resumed. |

If quitting would stop the daemon while any session is mid-turn, dash asks
first and lists how many sessions would be interrupted and how many keep
running untracked:

| Key | Choice |
| --- | --- |
| `enter` | Stop the daemon (default) |
| `k` | Keep it running in the background (stop it later with `ao stop`) |
| `esc` | Cancel and stay in the dashboard |

`ctrl+c` in this prompt leaves without stopping anything. A signal cannot
ask, so SIGTERM, SIGINT and SIGHUP keep the daemon running when any session is
mid-turn, and stop it otherwise. Sessions are counted across all projects,
whatever `--project` shows.

### The desktop app

The desktop app attaches only to a daemon it launched itself, matched by app
run id. When it opens while a dash-started daemon is running, it gracefully
replaces that daemon with its own (`POST /shutdown`, then starts a new one).
Because a dash-started daemon is headless, the replacement is kept alive after
the app quits. The two never run side by side on one data directory.

dash follows the change: its stream reconnects to the new daemon, help
switches to `Daemon: shared`, and on quit the daemon no longer matches
`daemon.json`, so dash leaves it running. The replacement interrupts Chat
sessions without a persistent host, as any daemon restart does.

## Daemon reads

| Purpose | Route |
| --- | --- |
| Projects | `GET /api/v1/projects` |
| Sessions | `GET /api/v1/sessions?active=true[&project=<id>]` |
| PR CI, review and thread counts | `GET /api/v1/sessions/{id}/pr` |
| Git view | `GET /api/v1/sessions/{id}`, `GET /api/v1/sessions/{id}/pr`, `GET /api/v1/sessions/{id}/workspace/manifest`, `GET /api/v1/sessions/{id}/workspace/events` (held while open), `POST /api/v1/prs/{n}/details` |
| Changed files | `GET /api/v1/sessions/{id}/workspace/manifest`, `POST /api/v1/sessions/{id}/workspace/diffs` |
| Archived sessions | `GET /api/v1/sessions?active=false&limit=50` |
| Notifications | `GET /api/v1/notifications` |
| Agents and models for a new worker | `GET /api/v1/agents/readiness`, `GET /api/v1/agents/{agent}/models`, `GET /api/v1/settings` |
| What a waiting session's subagents ask | `GET /api/v1/sessions?kind=subagent&parentSessionId=<id>&active=true`, then their conversations |
| Worker reports (details) | `GET /api/v1/reports?projectId=<id>` |
| Recent turns (details) | `GET /api/v1/sessions/{id}/history?limit=3` |
| Starting an exited agent before sending | `POST /api/v1/sessions/{id}/resume-agent` |
| Chat transcript | `GET /api/v1/sessions/{id}/conversation?limit=120&outputLimit=64` |
| A terminal session's open turn | `GET /mux` (WebSocket, held while its chat is open and its agent works) |
| Orchestrator overview | `GET /api/v1/sessions/{id}/conversation?limit=40&outputLimit=64`, `GET /api/v1/reports?projectId=<id>` |
| Finding a project already registered for a folder | `GET /api/v1/projects`, `GET /api/v1/projects/{id}` |
| Change stream | `GET /api/v1/events?after=latest` |
| Daemon identity and health | `running.json`, `GET /healthz`, `GET /readyz` |
| Stopping a daemon dash started | `POST /shutdown` |

Session names, reports, turns and chat messages are untrusted agent output.
The dashboard removes terminal escape sequences and control characters from
every value before drawing it; chat messages keep their line breaks and
indentation.

## Not yet supported

- Typing directly into a session's live terminal. Use the desktop app; for chat use
  the chat view.
- Attachments, changing the model or effort of a running chat, side chats, and
  editing earlier messages in the chat view. Use the desktop app.
- Workspace projects (several repositories under one folder) and cloud
  projects. Use `ao project add --as-workspace` or the desktop app.
- On board cards: artifacts, memory and token use, and reviewer avatars.
- Choosing the branch or issue for a new worker. Use `ao spawn`.
- Commenting on a diff or editing files. Use the desktop app.
- Merging a pull request that is part of a stack, and merging past branch
  protection as an administrator. Use the desktop app.
- Resolving review comments and AO reviews. Use `ao pr` and `ao review`.
