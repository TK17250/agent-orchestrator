package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

type dashSettingKind int

const (
	settingToggle dashSettingKind = iota
	settingChoice
	settingText
	settingLines
	settingInfo
)

const (
	dashOn  = "on"
	dashOff = "off"
)

type dashOption struct{ value, label string }

// dashSetting is one settings row. Labels follow the desktop app's.
type dashSetting struct {
	id, section, label, hint string
	kind                     dashSettingKind
	value                    string
	options                  []dashOption
	// summary replaces value on the row, for long or sensitive values.
	summary string
	// confirm is asked before turning the setting on.
	confirm string
	save    func(ctx context.Context, value string) error
}

func dashOnOff(on bool) string {
	if on {
		return dashOn
	}
	return dashOff
}

// Settings pages, in the desktop app's order. A project's page is
// dashPageProject followed by its id.
const (
	dashPageGeneral       = "general"
	dashPageAgents        = "agents"
	dashPageNotifications = "notifications"
	dashPageComputerUse   = "computerUse"
	dashPageMobile        = "mobile"
	dashPageMore          = "more"
	dashPageProject       = "project:"
)

// dashSettingsDTO mirrors the parts of controllers.SettingsResponse dash edits.
type dashSettingsDTO struct {
	HarnessDefaults map[string]struct {
		Permissions string `json:"permissions"`
	} `json:"harnessDefaults"`
	DefaultSessionMode        string   `json:"defaultSessionMode"`
	ChatHarnesses             []string `json:"chatHarnesses"`
	ChatHibernationEnabled    bool     `json:"chatHibernationEnabled"`
	VersionRefresh            bool     `json:"versionRefresh"`
	ComputerUse               bool     `json:"computerUse"`
	AccountHandoff            bool     `json:"accountHandoff"`
	ClaudeInChrome            string   `json:"claudeInChrome"`
	CommitAttribution         bool     `json:"commitAttribution"`
	SkillSharing              bool     `json:"skillSharing"`
	Canvas                    bool     `json:"canvas"`
	BotsExperience            bool     `json:"botsExperience"`
	OrchestratorMode          string   `json:"orchestratorMode"`
	OrchestratorNotifications struct {
		NeedsYou bool `json:"needsYou"`
		Routines bool `json:"routines"`
	} `json:"orchestratorNotifications"`
	ArchiveOnMerge       bool `json:"archiveOnMerge"`
	SessionRetentionDays int  `json:"sessionRetentionDays"`
	TrackerIntakeEnabled bool `json:"trackerIntakeEnabled"`
}

// dashMobileStatusDTO mirrors the parts of controllers.MobileStatusResponse dash
// edits. The pairing password is left out on purpose.
type dashMobileStatusDTO struct {
	Enabled             bool `json:"enabled"`
	BrowserRemoteAccess bool `json:"browserRemoteAccess"`
	UseTailscale        bool `json:"useTailscale"`
	SecurePairing       struct {
		Enabled bool `json:"enabled"`
	} `json:"securePairing"`
	KeepAwake struct {
		Supported bool `json:"supported"`
		Enabled   bool `json:"enabled"`
	} `json:"keepAwake"`
	RequireDeviceCredentials bool `json:"requireDeviceCredentials"`
}

// SleepIdleChats turns the daemon's idle Chat process shutdown on or off. The
// daemon forgets it on restart, so the dashboard sets it again on connect.
func (b httpDashBackend) SleepIdleChats(ctx context.Context, on bool) error {
	return b.c.patchJSON(ctx, "settings/chat-hibernation", map[string]bool{"enabled": on}, nil)
}

// StartOrchestrator starts a project's orchestrator, or returns the running one.
func (b httpDashBackend) StartOrchestrator(ctx context.Context, projectID string) (string, error) {
	var ensured struct {
		Orchestrator struct {
			ID string `json:"id"`
		} `json:"orchestrator"`
	}
	if err := b.c.postSetupJSON(ctx, "orchestrators", spawnOrchestratorAPIRequest{ProjectID: projectID}, &ensured); err != nil {
		return "", err
	}
	if ensured.Orchestrator.ID == "" {
		return "", errors.New("daemon returned no orchestrator")
	}
	return ensured.Orchestrator.ID, nil
}

// Settings reads one settings page.
func (b httpDashBackend) Settings(ctx context.Context, page string) ([]dashSetting, error) {
	if id, ok := strings.CutPrefix(page, dashPageProject); ok {
		return b.projectSettings(ctx, id)
	}
	if page == dashPageMobile {
		return b.mobileSettings(ctx)
	}
	var s dashSettingsDTO
	if err := b.c.getJSON(ctx, "settings", &s); err != nil {
		return nil, err
	}
	switch page {
	case dashPageAgents:
		return b.agentSettings(ctx, s)
	case dashPageNotifications:
		return b.notificationSettings(s), nil
	case dashPageComputerUse:
		return []dashSetting{
			b.settingSwitch("computer-use", "Computer use", "Let agents use this computer",
				"New chat sessions get tools to read the screen and operate desktop apps. Needs Cua Driver; install it and grant macOS permissions in the desktop app.", s.ComputerUse),
		}, nil
	default:
		return b.generalSettings(s), nil
	}
}

func (b httpDashBackend) settingSwitch(route, section, label, hint string, on bool) dashSetting {
	return dashSetting{id: route, section: section, label: label, hint: hint, kind: settingToggle, value: dashOnOff(on),
		save: func(ctx context.Context, value string) error {
			return b.c.patchJSON(ctx, "settings/"+route, map[string]bool{"enabled": value == dashOn}, nil)
		}}
}

func (b httpDashBackend) generalSettings(s dashSettingsDTO) []dashSetting {
	const sessions, advanced = "Sessions", "Advanced"
	interfaceHint := "Applies to new sessions. No installed agent supports chat yet."
	if len(s.ChatHarnesses) > 0 {
		interfaceHint = fmt.Sprintf("Applies to new sessions. %d agent%s can run in chat.", len(s.ChatHarnesses), pluralS(len(s.ChatHarnesses)))
	}
	days := []int{0, 7, 30, 90}
	if !slices.Contains(days, s.SessionRetentionDays) {
		days = append(days, s.SessionRetentionDays)
		slices.Sort(days)
	}
	retention := make([]dashOption, 0, len(days))
	for _, d := range days {
		label := "Never"
		if d > 0 {
			label = fmt.Sprintf("After %d days", d)
		}
		retention = append(retention, dashOption{strconv.Itoa(d), label})
	}
	return []dashSetting{
		{id: "session-interface", section: sessions, label: "Default session interface", hint: interfaceHint, kind: settingChoice,
			value: s.DefaultSessionMode, options: []dashOption{{"tui", "Terminal"}, {"chat", "Chat"}},
			save: func(ctx context.Context, value string) error {
				return b.c.patchJSON(ctx, "settings/session-interface", map[string]string{"defaultSessionMode": value}, nil)
			}},
		b.settingSwitch("archive-on-merge", sessions, "Archive on merge",
			"Archives a worker session once all its PRs merge. If you keep using it, it stays open until 7 days after your last message.", s.ArchiveOnMerge),
		{id: "session-retention", section: sessions, label: "Delete archived sessions",
			hint: "Archived sessions whose worktree is cleaned up are deleted for good after this long. Branches, pull requests and usage totals are kept.",
			kind: settingChoice, value: strconv.Itoa(s.SessionRetentionDays), options: retention,
			save: func(ctx context.Context, value string) error {
				n, err := strconv.Atoi(value)
				if err != nil {
					return err
				}
				return b.c.patchJSON(ctx, "settings/session-retention", map[string]int{"days": n}, nil)
			}},
		b.settingSwitch("skill-sharing", sessions, "Share skills between agents",
			"Every agent can use your skills from ~/.agents, ~/.claude and ~/.codex, inside Orchestrator only. Open sessions follow when they next resume.", s.SkillSharing),
		b.settingSwitch("commit-attribution", advanced, "Orchestrator attribution (beta)",
			"New sessions add an Orchestrator co-author line to their commits and a line to their PRs. Each project can turn either off.", s.CommitAttribution),
		b.settingSwitch("canvas", advanced, "Canvas", "Agents in new chat sessions can design on a canvas, shown in the desktop app.", s.Canvas),
		b.settingSwitch("bots-experience", advanced, "Bots Experience", "Show bots in the desktop app. Turning it off hides them and keeps them.", s.BotsExperience),
		{id: "orchestrator-mode", section: advanced, label: "Orchestrator V2", kind: settingToggle, value: dashOnOff(s.OrchestratorMode == "v2"),
			hint: "Experimental. The desktop app shows every project as an orchestrator. Switch back at any time; nothing is lost.",
			save: func(ctx context.Context, value string) error {
				mode := "v1"
				if value == dashOn {
					mode = "v2"
				}
				return b.c.patchJSON(ctx, "settings/orchestrator-mode", map[string]string{"mode": mode}, nil)
			}},
	}
}

var dashPermissionOptions = []dashOption{
	{"", "Not set"},
	{string(domain.PermissionModeDefault), "Use agent permissions"},
	{string(domain.PermissionModeAcceptEdits), "Accept edits"},
	{string(domain.PermissionModeAuto), "Auto"},
	{string(domain.PermissionModeBypassPermissions), "Bypass permissions"},
}

func (b httpDashBackend) agentReadiness(ctx context.Context) ([]agentReadinessSnapshot, error) {
	var res agentReadinessResponse
	err := b.c.getJSON(ctx, "agents/readiness", &res)
	return res.Agents, err
}

func (b httpDashBackend) agentSettings(ctx context.Context, s dashSettingsDTO) ([]dashSetting, error) {
	agents, err := b.agentReadiness(ctx)
	if err != nil {
		return nil, err
	}
	claude := string(domain.HarnessClaudeCode)
	rows := []dashSetting{
		b.settingSwitch("account-handoff", "Accounts", "Move to another account at a usage limit",
			"A chat turn refused for a usage limit moves its session to another signed-in account of the same agent with room, and retries once.", s.AccountHandoff),
		b.settingSwitch("version-refresh", "Updates", "Move open sessions to new versions automatically",
			"After an agent update, idle sessions restart on the new version instead of waiting for you to restart them.", s.VersionRefresh),
		{id: "claude-permissions", section: "Claude Code", label: "Default permissions",
			hint: "The mode new Claude Code sessions start in when neither the session nor its project sets one.",
			kind: settingChoice, value: s.HarnessDefaults[claude].Permissions, options: dashPermissionOptions,
			save: func(ctx context.Context, value string) error {
				return b.c.patchJSON(ctx, "settings/harness-defaults/"+claude, map[string]string{"permissions": value}, nil)
			}},
		{id: "claude-in-chrome", section: "Claude Code", label: "Use Claude in Chrome",
			hint: "Lets Claude Code act in your Chrome, signed in as you. Open Claude chats restart in the background to apply a change.",
			kind: settingChoice, value: s.ClaudeInChrome, options: []dashOption{{"follow", "Follow Claude's setting"}, {dashOn, "On"}, {dashOff, "Off"}},
			save: func(ctx context.Context, value string) error {
				return b.c.patchJSON(ctx, "settings/claude-in-chrome", map[string]string{"mode": value}, nil)
			}},
	}
	for _, a := range agents {
		if a.Installation.State != "installed" {
			continue
		}
		rows = append(rows, dashSetting{id: "agent:" + a.ID, section: "Installed agents", label: dashClean(a.Label), kind: settingInfo,
			value: dashSentence(a.Authentication.State), hint: "Install, sign in and update agents in the desktop app or with the agent's own command."})
	}
	return rows, nil
}

func (b httpDashBackend) notificationSettings(s dashSettingsDTO) []dashSetting {
	row := func(key, label, hint string, on bool) dashSetting {
		return dashSetting{id: key, section: "Orchestrator", label: label, hint: hint, kind: settingToggle, value: dashOnOff(on),
			save: func(ctx context.Context, value string) error {
				return b.c.patchJSON(ctx, "settings/orchestrator-notifications", map[string]bool{key: value == dashOn}, nil)
			}}
	}
	return []dashSetting{
		row("needsYou", "When it needs you", "It asks a question, needs your approval, or is stuck waiting for you.", s.OrchestratorNotifications.NeedsYou),
		row("routines", "Routines", "A routine finished and has a result for you.", s.OrchestratorNotifications.Routines),
	}
}

func (b httpDashBackend) mobileSettings(ctx context.Context) ([]dashSetting, error) {
	var s dashMobileStatusDTO
	if err := b.c.getJSON(ctx, "mobile/status", &s); err != nil {
		return nil, err
	}
	const section = "Connect mobile"
	row := func(route, label, hint string, on bool) dashSetting {
		return dashSetting{id: route, section: section, label: label, hint: hint, kind: settingToggle, value: dashOnOff(on),
			save: func(ctx context.Context, value string) error {
				return b.c.postJSON(ctx, "mobile/"+route, map[string]bool{"enabled": value == dashOn}, nil)
			}}
	}
	rows := []dashSetting{{id: "enable", section: section, label: "Connect mobile", kind: settingToggle, value: dashOnOff(s.Enabled),
		hint:    "Paired phones can reach this computer. Pair a phone from the desktop app.",
		confirm: "This opens a password-protected listener on your network so paired phones can connect.",
		save: func(ctx context.Context, value string) error {
			route := "mobile/disable"
			if value == dashOn {
				route = "mobile/enable"
			}
			return b.c.postSetupJSON(ctx, route, struct{}{}, nil)
		}}}
	if s.KeepAwake.Supported {
		rows = append(rows, row("keep-awake", "Keep this Mac awake", "Stay reachable from your phone while you're away.", s.KeepAwake.Enabled))
	}
	return append(rows,
		row("browser-control", "Browser control", "Paired phones can view and control session browsers.", s.BrowserRemoteAccess),
		row("require-device-credentials", "Require device credentials", "Refuse the shared password; every device needs its own credential.", s.RequireDeviceCredentials),
		row("tailscale", "Use Tailscale", "Offer this computer's Tailscale address to paired phones.", s.UseTailscale),
		row("secure-pairing", "Secure pairing", "Serve the connection over HTTPS with Tailscale.", s.SecurePairing.Enabled),
	), nil
}

// dashLines splits an edited multi-line value into its non-empty lines.
func dashLines(value string) []string {
	var out []string
	for _, line := range strings.Split(value, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			out = append(out, line)
		}
	}
	return out
}

func dashCount(n int, noun string) string {
	if n == 0 {
		return "None"
	}
	return fmt.Sprintf("%d %s%s", n, noun, pluralS(n))
}

func dashInherit(v *bool) string {
	if v == nil {
		return ""
	}
	return dashOnOff(*v)
}

func dashFromInherit(value string) *bool {
	if value == "" {
		return nil
	}
	on := value == dashOn
	return &on
}

// dashSwitchRole changes a role's agent. The old agent's model settings mean
// nothing to the new one, so they are cleared.
func dashSwitchRole(role *roleOverride, agent string) {
	if role.Agent == agent {
		return
	}
	role.Agent = agent
	role.AgentConfig.Model, role.AgentConfig.Effort, role.AgentConfig.Mode = "", "", ""
}

func dashSwitchReviewer(cfg *projectConfig, agent string) {
	switch {
	case agent == "":
		cfg.Reviewers = nil
	case len(cfg.Reviewers) == 0 || cfg.Reviewers[0].Harness != agent:
		cfg.Reviewers = []reviewerConfig{{Harness: agent}}
	}
}

func (b httpDashBackend) renameProject(ctx context.Context, id, name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return errors.New("project name is required")
	}
	cfg, err := b.c.currentProjectConfig(ctx, id)
	if err != nil {
		return err
	}
	body := struct {
		DisplayName string        `json:"displayName"`
		Config      projectConfig `json:"config"`
	}{name, cfg}
	return b.c.putJSON(ctx, "projects/"+url.PathEscape(id), body, nil)
}

func (b httpDashBackend) projectSettings(ctx context.Context, id string) ([]dashSetting, error) {
	var res projectGetResult
	if err := b.c.getJSON(ctx, "projects/"+url.PathEscape(id), &res); err != nil {
		return nil, err
	}
	if res.Status == "degraded" {
		return nil, fmt.Errorf("project config is unavailable (degraded): %s", res.Project.ResolveError)
	}
	var global dashSettingsDTO
	if err := b.c.getJSON(ctx, "settings", &global); err != nil {
		return nil, err
	}
	agents, err := b.agentReadiness(ctx)
	if err != nil {
		return nil, err
	}
	cfg := projectConfig{}
	if res.Project.Config != nil {
		cfg = *res.Project.Config
	}
	edit := func(change func(*projectConfig, string) error) func(context.Context, string) error {
		return func(ctx context.Context, value string) error {
			_, err := b.c.editProjectConfig(ctx, id, func(c *projectConfig) error { return change(c, value) })
			return err
		}
	}
	set := func(change func(*projectConfig, string)) func(context.Context, string) error {
		return edit(func(c *projectConfig, value string) error { change(c, value); return nil })
	}

	agentOptions := func(current, unset string, allowed func(string) bool) []dashOption {
		options := []dashOption{{"", unset}}
		seen := current == ""
		for _, a := range agents {
			if (a.Installation.State != "installed" && a.ID != current) || !allowed(a.ID) {
				continue
			}
			seen = seen || a.ID == current
			options = append(options, dashOption{a.ID, dashClean(a.Label)})
		}
		if !seen {
			options = append(options, dashOption{current, current})
		}
		return options
	}
	anyAgent := func(string) bool { return true }
	canReview := func(id string) bool {
		return slices.Contains(domain.AllReviewerHarnesses, domain.ReviewerHarness(id))
	}
	reviewer := ""
	if len(cfg.Reviewers) > 0 {
		reviewer = cfg.Reviewers[0].Harness
	}
	inherit := func(def string) []dashOption { return []dashOption{{"", def}, {dashOn, "On"}, {dashOff, "Off"}} }
	var attribution attributionConfig
	if cfg.Attribution != nil {
		attribution = *cfg.Attribution
	}
	setAttribution := func(change func(*attributionConfig, bool)) func(context.Context, string) error {
		return set(func(c *projectConfig, value string) {
			next := attributionConfig{}
			if c.Attribution != nil {
				next = *c.Attribution
			}
			change(&next, value == dashOn)
			c.Attribution = &next
			if next == (attributionConfig{}) {
				c.Attribution = nil
			}
		})
	}
	text := func(id, section, label, hint, value string, change func(*projectConfig, string)) dashSetting {
		return dashSetting{id: id, section: section, label: label, hint: hint, kind: settingText, value: value,
			save: set(func(c *projectConfig, v string) { change(c, strings.TrimSpace(v)) })}
	}
	toggle := func(id, section, label, hint string, on bool, change func(*projectConfig, bool)) dashSetting {
		return dashSetting{id: id, section: section, label: label, hint: hint, kind: settingToggle, value: dashOnOff(on),
			save: set(func(c *projectConfig, v string) { change(c, v == dashOn) })}
	}
	choice := func(id, section, label, hint, value string, options []dashOption, change func(*projectConfig, string)) dashSetting {
		return dashSetting{id: id, section: section, label: label, hint: hint, kind: settingChoice, value: value, options: options, save: set(change)}
	}
	rules := func(id, label, hint, value string, change func(*projectConfig, string)) dashSetting {
		return dashSetting{id: id, section: "Instructions", label: label, hint: hint, kind: settingLines, value: value,
			summary: dashCount(len(dashLines(value)), "line"), save: set(change)}
	}
	steps := func(id, label, hint string, value []string, change func(*projectConfig, []string)) dashSetting {
		row := dashSetting{id: id, section: "Scripts", label: label, hint: hint + " One command per line.", kind: settingLines,
			value: strings.Join(value, "\n"), summary: dashCount(len(value), "step"),
			save: set(func(c *projectConfig, v string) { change(c, dashLines(v)) })}
		if slices.ContainsFunc(value, func(s string) bool { return strings.Contains(s, "\n") }) {
			row.kind, row.value = settingInfo, row.summary
			row.hint = "A step has several lines, which this list cannot keep. Edit it in the desktop app."
		}
		return row
	}

	const (
		general, agentsSection, prs, issues = "General", "Agents", "Pull requests", "Issues"
		modelHint                           = "A model id the agent offers; empty uses its default."
	)
	rows := []dashSetting{
		{id: "name", section: general, label: "Project name", kind: settingText, value: dashClean(res.Project.Name),
			save: func(ctx context.Context, value string) error { return b.renameProject(ctx, id, value) }},
		{id: "path", section: general, label: "Project folder", kind: settingInfo, value: dashClean(res.Project.Path)},
		{id: "repo", section: general, label: "Repository", kind: settingInfo, value: emptyDash(dashClean(res.Project.Repo))},
		text("defaultBranch", general, "Default branch", "New worktrees start from this branch. Empty or auto follows the repository.", cfg.DefaultBranch,
			func(c *projectConfig, v string) { c.DefaultBranch = v }),
		text("sessionPrefix", general, "Session prefix", "Overrides the prefix of new session ids.", cfg.SessionPrefix,
			func(c *projectConfig, v string) { c.SessionPrefix = v }),

		choice("worker", agentsSection, "Worker agent", "Applies to new workers. Changing it clears the worker model.", cfg.Worker.Agent,
			agentOptions(cfg.Worker.Agent, "Not set", anyAgent), func(c *projectConfig, v string) { dashSwitchRole(&c.Worker, v) }),
		text("workerModel", agentsSection, "Worker model", modelHint, cmp.Or(cfg.Worker.AgentConfig.Model, cfg.AgentConfig.Model),
			func(c *projectConfig, v string) { c.Worker.AgentConfig.Model = v }),
		text("workerEffort", agentsSection, "Worker effort", "Reasoning effort, such as low, medium or high; empty uses the model's default.", cmp.Or(cfg.Worker.AgentConfig.Effort, cfg.AgentConfig.Effort),
			func(c *projectConfig, v string) { c.Worker.AgentConfig.Effort = v }),
		choice("workerPermissions", agentsSection, "Worker approval", "What new workers may do without asking.", cmp.Or(cfg.Worker.AgentConfig.Permissions, cfg.AgentConfig.Permissions),
			dashPermissionOptions, func(c *projectConfig, v string) { c.Worker.AgentConfig.Permissions = v }),
		choice("orchestrator", agentsSection, "Orchestrator agent", "Applies the next time this project's orchestrator starts. Changing it clears the orchestrator model.", cfg.Orchestrator.Agent,
			agentOptions(cfg.Orchestrator.Agent, "Not set", anyAgent), func(c *projectConfig, v string) { dashSwitchRole(&c.Orchestrator, v) }),
		text("orchestratorModel", agentsSection, "Orchestrator model", modelHint, cmp.Or(cfg.Orchestrator.AgentConfig.Model, cfg.AgentConfig.Model),
			func(c *projectConfig, v string) { c.Orchestrator.AgentConfig.Model = v }),
		text("orchestratorEffort", agentsSection, "Orchestrator effort", "Reasoning effort, such as low, medium or high; empty uses the model's default.", cmp.Or(cfg.Orchestrator.AgentConfig.Effort, cfg.AgentConfig.Effort),
			func(c *projectConfig, v string) { c.Orchestrator.AgentConfig.Effort = v }),
		choice("orchestratorPermissions", agentsSection, "Orchestrator approval", "What the orchestrator may do without asking.", cmp.Or(cfg.Orchestrator.AgentConfig.Permissions, cfg.AgentConfig.Permissions),
			dashPermissionOptions, func(c *projectConfig, v string) { c.Orchestrator.AgentConfig.Permissions = v }),
		choice("reviewer", agentsSection, "Reviewer agent", "Reviews the project's pull requests.", reviewer,
			agentOptions(reviewer, "Same as the worker", canReview), dashSwitchReviewer),

		toggle("autoReview", prs, "Auto review PRs", "New worker sessions review their pull requests automatically.", cfg.AutoReview,
			func(c *projectConfig, on bool) { c.AutoReview = on }),
		toggle("workersRequestReview", prs, "Workers request a built-in review", "New workers start an Orchestrator review of their own PR once it is ready, and again after each fix.", cfg.WorkersRequestReview,
			func(c *projectConfig, on bool) { c.WorkersRequestReview = on }),
		choice("terminateOnPrMerge", prs, "Archive on merge", "Archives new workers once their PRs merge.", dashInherit(cfg.TerminateOnPRMerge),
			inherit("Same as General"), func(c *projectConfig, v string) { c.TerminateOnPRMerge = dashFromInherit(v) }),
		choice("autoInjectCI", prs, "Fix failing CI", "New sessions get failing checks and merge conflicts to fix.", dashInherit(cfg.AutoInjectCI),
			inherit("Default (on)"), func(c *projectConfig, v string) { c.AutoInjectCI = dashFromInherit(v) }),
		choice("autoInjectReview", prs, "Fix review comments", "New sessions get PR review comments to fix.", dashInherit(cfg.AutoInjectReview),
			inherit("Default (on)"), func(c *projectConfig, v string) { c.AutoInjectReview = dashFromInherit(v) }),
		{id: "commitTrailer", section: prs, label: "Add Orchestrator as a commit co-author", hint: "Only applies while Orchestrator attribution (General) is on.",
			kind: settingToggle, value: dashOnOff(!attribution.DisableCommitTrailer),
			save: setAttribution(func(a *attributionConfig, on bool) { a.DisableCommitTrailer = !on })},
		{id: "prFooter", section: prs, label: "Add an Orchestrator line to PRs", hint: "Only applies while Orchestrator attribution (General) is on.",
			kind: settingToggle, value: dashOnOff(!attribution.DisablePRFooter),
			save: setAttribution(func(a *attributionConfig, on bool) { a.DisablePRFooter = !on })},

		text("intakeAssignee", issues, "Intake assignee", "Only issues assigned to this user (or * for anyone) can start workers.", cfg.TrackerIntake.Assignee,
			func(c *projectConfig, v string) { c.TrackerIntake.Assignee = v }),
		text("intakeLabel", issues, "Intake label", "Only issues with this label start workers.", cfg.TrackerIntake.Label,
			func(c *projectConfig, v string) { c.TrackerIntake.Label = v }),
		{id: "intake", section: issues, label: "Start workers from issues", hint: "Set an assignee first.", kind: settingToggle, value: dashOnOff(cfg.TrackerIntake.Enabled),
			save: edit(func(c *projectConfig, v string) error {
				if v == dashOn && c.TrackerIntake.Assignee == "" {
					return errors.New("enabling intake requires an assignee")
				}
				c.TrackerIntake.Enabled = v == dashOn
				return nil
			})},

		toggle("browserTemporary", "Browser", "Start in a temporary browser", "Starts signed out and is cleared when the session ends.", cfg.BrowserTemporary,
			func(c *projectConfig, on bool) { c.BrowserTemporary = on }),

		rules("agentRules", "Worker instructions", "Standing instructions for new workers.", cfg.AgentRules,
			func(c *projectConfig, v string) { c.AgentRules = v }),
		rules("orchestratorRules", "Orchestrator instructions", "Standing instructions for the orchestrator.", cfg.OrchestratorRules,
			func(c *projectConfig, v string) { c.OrchestratorRules = v }),
		rules("reviewerRules", "Reviewer instructions", "Standing instructions for reviewers.", cfg.ReviewerRules,
			func(c *projectConfig, v string) { c.ReviewerRules = v }),

		steps("postCreate", "Setup", "Runs before the agent starts in a new worktree; a failed step stops the start.", cfg.PostCreate,
			func(c *projectConfig, v []string) { c.PostCreate = v }),
		steps("preRemove", "Cleanup", "Runs before a worktree is removed; a failed step keeps it.", cfg.PreRemove,
			func(c *projectConfig, v []string) { c.PreRemove = v }),
	}
	if !global.TrackerIntakeEnabled {
		rows = slices.DeleteFunc(rows, func(s dashSetting) bool { return s.section == issues })
	}
	return append(rows, b.projectEnvironment(cfg, edit)), nil
}

func (b httpDashBackend) projectEnvironment(cfg projectConfig, edit func(func(*projectConfig, string) error) func(context.Context, string) error) dashSetting {
	keys := slices.Sorted(maps.Keys(cfg.Env))
	lines := make([]string, 0, len(keys))
	multiline := false
	for _, k := range keys {
		multiline = multiline || strings.Contains(cfg.Env[k], "\n")
		lines = append(lines, k+"="+cfg.Env[k])
	}
	row := dashSetting{id: "env", section: "Environment", label: "Variables", kind: settingLines,
		value: strings.Join(lines, "\n"), summary: dashCount(len(keys), "variable"),
		hint: "Passed to new sessions, one KEY=value per line. Opening it shows the values.",
		save: edit(func(c *projectConfig, v string) error {
			env := map[string]string{}
			for _, line := range strings.Split(v, "\n") {
				if strings.TrimSpace(line) == "" {
					continue
				}
				key, value, ok := strings.Cut(line, "=")
				if key = strings.TrimSpace(key); !ok || key == "" {
					return errors.New("write each variable as KEY=value")
				}
				env[key] = value
			}
			c.Env = env
			if len(env) == 0 {
				c.Env = nil
			}
			return nil
		})}
	if multiline {
		row.kind, row.value = settingInfo, row.summary
		row.hint = "A value has several lines, which this list cannot keep. Edit it in the desktop app."
	}
	return row
}
