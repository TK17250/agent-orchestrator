package cli

import (
	"cmp"
	"context"
	"fmt"
	"net/url"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
)

const (
	spawnFieldName = iota
	spawnFieldPrompt
	spawnFieldAgent
	spawnFieldModel
	spawnFieldEffort
	spawnFields
)

// dashSpawnRequest is one new worker; an empty agent, model or effort leaves
// the choice to the project.
type dashSpawnRequest struct {
	Project, Name, Prompt, Agent, Model, Effort string
}

// Agents lists the installed agents a worker can run on.
func (b httpDashBackend) Agents(ctx context.Context) ([]dashOption, error) {
	agents, err := b.agentReadiness(ctx)
	if err != nil {
		return nil, err
	}
	var out []dashOption
	for _, a := range agents {
		if a.Installation.State != "installed" {
			continue
		}
		label := cmp.Or(dashClean(a.Label), a.ID)
		if a.Authentication.State == "unauthorized" {
			label += " (not signed in)"
		}
		out = append(out, dashOption{value: a.ID, label: label})
	}
	return out, nil
}

// Models lists the models an agent offers, as the app's model pickers do.
func (b httpDashBackend) Models(ctx context.Context, agent, project string) ([]agentModel, error) {
	var catalog agentModelCatalog
	if err := b.c.getJSON(ctx, apiPath("agents/"+url.PathEscape(agent)+"/models", url.Values{"projectId": {project}}), &catalog); err != nil {
		return nil, err
	}
	var settings agentDefaultsDTO
	_ = b.c.getJSON(ctx, "settings", &settings)
	return slices.DeleteFunc(offeredAgentModels(catalog, settings.HarnessDefaults[agent].DisabledModels), func(m agentModel) bool {
		return m.UnavailableReason != ""
	}), nil
}

// dashSpawnChoice is the new-worker form's agent, model and effort pickers.
type dashSpawnChoice struct {
	agents        []dashOption
	agentsLoaded  bool
	agent         string
	model, effort string
	// models holds each agent's list once its model field was opened.
	models  map[string][]agentModel
	problem string
}

type (
	dashAgentsMsg struct {
		agents []dashOption
		err    error
	}
	dashModelsMsg struct {
		agent, project string
		models         []agentModel
		err            error
	}
)

func (m dashModel) fetchAgents() tea.Cmd {
	backend, ctx := m.backend, m.ctx
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, dashFetchTimeout)
		defer cancel()
		agents, err := backend.Agents(ctx)
		return dashAgentsMsg{agents: agents, err: err}
	}
}

func (m dashModel) applyAgents(msg dashAgentsMsg) dashModel {
	m.spawnPick.agentsLoaded = true
	m.spawnPick.agents = msg.agents
	if msg.err != nil {
		m.spawnPick.problem = "Could not read the agents: " + msg.err.Error()
	}
	return m
}

// fetchModels reads the chosen agent's models the first time they are needed,
// not for every agent passed on the way.
func (m dashModel) fetchModels() tea.Cmd {
	agent, project := m.spawnPick.agent, m.spawnTarget
	if _, known := m.spawnPick.models[agent]; known || agent == "" {
		return nil
	}
	backend, ctx := m.backend, m.ctx
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, dashFetchTimeout)
		defer cancel()
		models, err := backend.Models(ctx, agent, project)
		return dashModelsMsg{agent: agent, project: project, models: models, err: err}
	}
}

func (m dashModel) applyModels(msg dashModelsMsg) dashModel {
	if msg.project != m.spawnTarget {
		return m
	}
	if msg.err != nil {
		m.spawnPick.problem = "Could not read the models: " + msg.err.Error()
		return m
	}
	models := map[string][]agentModel{msg.agent: msg.models}
	for agent, known := range m.spawnPick.models {
		if agent != msg.agent {
			models[agent] = known
		}
	}
	m.spawnPick.models = models
	return m
}

// spawnOptions are the choices of a picker field, its default first.
func (m dashModel) spawnOptions(field int) []dashOption {
	p := m.spawnPick
	switch field {
	case spawnFieldAgent:
		return append([]dashOption{{"", "Project default"}}, p.agents...)
	case spawnFieldModel:
		out := []dashOption{{"", "Default"}}
		for _, model := range p.models[p.agent] {
			out = append(out, dashOption{model.ID, cmp.Or(dashClean(model.Label), dashClean(model.ID))})
		}
		return out
	case spawnFieldEffort:
		out := []dashOption{{"", "Default"}}
		for _, model := range p.models[p.agent] {
			if model.ID == p.model && p.model != "" {
				for _, effort := range model.Efforts {
					out = append(out, dashOption{effort, dashSentence(effort)})
				}
			}
		}
		return out
	}
	return nil
}

func (m *dashModel) spawnValue(field int) *string {
	switch field {
	case spawnFieldModel:
		return &m.spawnPick.model
	case spawnFieldEffort:
		return &m.spawnPick.effort
	}
	return &m.spawnPick.agent
}

// pickSpawn changes a picker: the arrows step through it, and a letter jumps to
// the next choice that starts with it.
func (m dashModel) pickSpawn(keyName string) dashModel {
	options := m.spawnOptions(m.spawnField)
	value := m.spawnValue(m.spawnField)
	at := max(slices.IndexFunc(options, func(o dashOption) bool { return o.value == *value }), 0)
	next := at
	switch keyName {
	case "right", "down":
		next = (at + 1) % len(options)
	case "left", "up":
		next = (at - 1 + len(options)) % len(options)
	default:
		if len([]rune(keyName)) != 1 {
			return m
		}
		for i := 1; i <= len(options); i++ {
			if o := (at + i) % len(options); strings.HasPrefix(strings.ToLower(options[o].label), strings.ToLower(keyName)) {
				next = o
				break
			}
		}
	}
	if next == at {
		return m
	}
	*value = options[next].value
	switch m.spawnField {
	case spawnFieldAgent:
		m.spawnPick.model, m.spawnPick.effort, m.spawnPick.problem = "", "", ""
	case spawnFieldModel:
		m.spawnPick.effort = ""
	}
	return m
}

func (m dashModel) focusSpawnField(field int) (tea.Model, tea.Cmd) {
	m.spawnField = (field + spawnFields) % spawnFields
	m.spawnName.Blur()
	m.spawnPrompt.Blur()
	var cmd tea.Cmd
	switch m.spawnField {
	case spawnFieldName:
		cmd = m.spawnName.Focus()
	case spawnFieldPrompt:
		cmd = m.spawnPrompt.Focus()
	case spawnFieldModel, spawnFieldEffort:
		cmd = m.fetchModels()
	}
	return m, cmd
}

func (m dashModel) renderSpawnPicker(field, w int) []string {
	label := map[int]string{spawnFieldAgent: "Agent", spawnFieldModel: "Model", spawnFieldEffort: "Effort"}[field]
	active := m.spawnField == field
	options := m.spawnOptions(field)
	value := *m.spawnValue(field)
	at := max(slices.IndexFunc(options, func(o dashOption) bool { return o.value == value }), 0)
	text := dashChoice(options[at].label, active)
	note := ""
	_, modelsKnown := m.spawnPick.models[m.spawnPick.agent]
	switch {
	case !active:
	case m.spawnPick.problem != "":
		note = dashClean(m.spawnPick.problem)
	case field == spawnFieldAgent && !m.spawnPick.agentsLoaded, field != spawnFieldAgent && m.spawnPick.agent != "" && !modelsKnown:
		note = "Loading…"
	case field != spawnFieldAgent && m.spawnPick.agent == "":
		note = "Choose an agent first"
	case field == spawnFieldEffort && m.spawnPick.model == "":
		note = "Choose a model first"
	case field == spawnFieldEffort && len(options) == 1:
		note = "This model has no effort levels"
	case len(options) > 1:
		note = fmt.Sprintf("%d of %d", at+1, len(options))
	}
	return []string{fitLine(dashFieldLabel(fitText(label, 8), active)+text+"   "+dashMuted.Render(note), w)}
}
