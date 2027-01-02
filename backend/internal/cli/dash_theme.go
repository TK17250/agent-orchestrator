package cli

import (
	"image/color"

	"charm.land/bubbles/v2/textarea"
	"charm.land/bubbles/v2/textinput"
	"charm.land/lipgloss/v2"
)

// dashPalette is one appearance of a named theme.
type dashPalette struct {
	bg, element, text, muted, accent               string
	red, orange, yellow, green, blue, purple, cyan string
}

type dashTheme struct {
	id, label   string
	dark, light dashPalette
}

const (
	// dashThemeTerminal keeps the terminal's own background and text colours.
	dashThemeTerminal = "terminal"

	dashAppearanceSystem = "system"
	dashAppearanceDark   = "dark"
	dashAppearanceLight  = "light"
)

// dashThemes mirrors packages/shared/theme/palettes.ts, the desktop and mobile catalog.
var dashThemes = []dashTheme{
	{"orchestrate", "Orchestrate",
		dashPalette{"#1c1b1a", "#2f2e2d", "#f6f5f4", "#a9a7a6", "#338ad3", "#ff6467", "#f06445", "#facc15", "#4ade80", "#60a5fa", "#c084fc", "#56b6c2"},
		dashPalette{"#fbfaf9", "#f1f0ef", "#121111", "#5f5d5c", "#338ad3", "#e7000b", "#c2412d", "#ca8a04", "#16a34a", "#2563eb", "#9333ea", "#3d7a7a"}},
	{"vercel", "Vercel",
		dashPalette{"#0a0a0a", "#1f1f1f", "#ededed", "#a1a1a1", "#52a8ff", "#ff6166", "#ff990a", "#ffb224", "#63c46d", "#52a8ff", "#bf7af0", "#0ac7b4"},
		dashPalette{"#ffffff", "#ebebeb", "#171717", "#666666", "#0068d6", "#cb2a2f", "#bd4b00", "#a35200", "#297a3a", "#0068d6", "#7d3cba", "#067a6e"}},
	{"github", "GitHub",
		dashPalette{"#0d1117", "#262c36", "#e6edf3", "#9198a1", "#4493f8", "#f85149", "#db6d28", "#d29922", "#3fb950", "#58a6ff", "#ab7df8", "#39c5cf"},
		dashPalette{"#ffffff", "#eaeef2", "#1f2328", "#59636e", "#0969da", "#d1242f", "#bc4c00", "#9a6700", "#1a7f37", "#0969da", "#8250df", "#1b7c83"}},
	{"one", "One",
		dashPalette{"#282c34", "#3a3f4b", "#c8ccd4", "#9da5b4", "#61afef", "#e06c75", "#d19a66", "#e5c07b", "#98c379", "#61afef", "#c678dd", "#56b6c2"},
		dashPalette{"#fafafa", "#e5e5e6", "#383a42", "#696c77", "#4078f2", "#e45649", "#986801", "#986801", "#50a14f", "#4078f2", "#a626a4", "#0184bc"}},
	{"catppuccin", "Catppuccin",
		dashPalette{"#1e1e2e", "#313244", "#cdd6f4", "#a6adc8", "#cba6f7", "#f38ba8", "#fab387", "#f9e2af", "#a6e3a1", "#89b4fa", "#cba6f7", "#94e2d5"},
		dashPalette{"#eff1f5", "#dce0e8", "#474a63", "#696c81", "#8839ef", "#d20f39", "#f15800", "#c77800", "#3d9d28", "#1e66f5", "#8839ef", "#179299"}},
	{"tokyo-night", "Tokyo Night",
		dashPalette{"#1a1b26", "#292e42", "#c0caf5", "#9aa5ce", "#7aa2f7", "#f7768e", "#ff9e64", "#e0af68", "#9ece6a", "#7aa2f7", "#bb9af7", "#7dcfff"},
		dashPalette{"#e1e2e7", "#c4c8da", "#153894", "#50609d", "#2e7de9", "#f42864", "#b15c00", "#8c6c3e", "#587539", "#2e7de9", "#9854f1", "#007197"}},
	{"dracula", "Dracula",
		dashPalette{"#282a36", "#44475a", "#f8f8f2", "#a7acc8", "#bd93f9", "#ff5555", "#ffb86c", "#f1fa8c", "#50fa7b", "#8be9fd", "#bd93f9", "#8be9fd"},
		dashPalette{"#fffbeb", "#ecead8", "#1f1f1f", "#6c664b", "#644ac9", "#cb3a2a", "#a34d14", "#846e15", "#14710a", "#036a96", "#644ac9", "#036a96"}},
	{"nord", "Nord",
		dashPalette{"#2e3440", "#3b4252", "#eceff4", "#a5afc2", "#88c0d0", "#bf616a", "#d08770", "#ebcb8b", "#a3be8c", "#81a1c1", "#b48ead", "#8fbcbb"},
		dashPalette{"#eceff4", "#d8dee9", "#2e3440", "#4c566a", "#5e81ac", "#a5434c", "#a3593b", "#8a6d1f", "#4f7a3a", "#5e81ac", "#8a5f82", "#3b7f86"}},
	{"gruvbox", "Gruvbox",
		dashPalette{"#282828", "#3c3836", "#ebdbb2", "#a89984", "#83a598", "#fb4934", "#fe8019", "#fabd2f", "#b8bb26", "#83a598", "#d3869b", "#8ec07c"},
		dashPalette{"#fbf1c7", "#ebdbb2", "#3c3836", "#776a5f", "#076678", "#9d0006", "#af3a03", "#b57614", "#79740e", "#076678", "#8f3f71", "#427b58"}},
	{"rose-pine", "Rosé Pine",
		dashPalette{"#191724", "#26233a", "#e0def4", "#908caa", "#c4a7e7", "#eb6f92", "#ebbcba", "#f6c177", "#9ccfd8", "#569fba", "#c4a7e7", "#9ccfd8"},
		dashPalette{"#faf4ed", "#f2e9e1", "#4f4a71", "#706c89", "#907aa9", "#b4637a", "#ca7672", "#c77d00", "#56949f", "#286983", "#907aa9", "#56949f"}},
	{"solarized", "Solarized",
		dashPalette{"#002b36", "#073642", "#c5cdcd", "#93a1a1", "#268bd2", "#dc322f", "#cb4b16", "#b58900", "#859900", "#268bd2", "#6c71c4", "#2aa198"},
		dashPalette{"#fdf6e3", "#eee8d5", "#073642", "#586e75", "#268bd2", "#dc322f", "#cb4b16", "#b28700", "#839700", "#268bd2", "#6c71c4", "#249d94"}},
	{"kanagawa", "Kanagawa",
		dashPalette{"#1f1f28", "#363646", "#dcd7ba", "#a6a69c", "#7e9cd8", "#e46876", "#ffa066", "#e6c384", "#98bb6c", "#7e9cd8", "#957fb8", "#7aa89f"},
		dashPalette{"#f2ecbc", "#e5ddb0", "#424251", "#6c695c", "#4d699b", "#c84053", "#cc6d00", "#77713f", "#6f894e", "#4d699b", "#624c83", "#597b75"}},
	{"vscode", "VS Code",
		dashPalette{"#1f1f1f", "#313131", "#cccccc", "#9d9d9d", "#4daafc", "#f85149", "#d18616", "#cca700", "#2ea043", "#4daafc", "#b180d7", "#29b8db"},
		dashPalette{"#ffffff", "#e5e5e5", "#3b3b3b", "#6e6e6e", "#005fb8", "#cd3131", "#b5520a", "#895503", "#107c10", "#005fb8", "#8a46c9", "#0e7490"}},
	{"monokai", "Monokai",
		dashPalette{"#2d2a2e", "#403e41", "#fcfcfa", "#a9a8a9", "#ffd866", "#ff6188", "#fc9867", "#ffd866", "#a9dc76", "#78dce8", "#ab9df2", "#78dce8"},
		dashPalette{"#faf4f2", "#e6e0de", "#29242a", "#706b6e", "#cc7a0a", "#e14775", "#e16032", "#cc7a0a", "#269d69", "#1c8ca8", "#7058be", "#1c8ca8"}},
	{"material", "Material",
		dashPalette{"#212121", "#323232", "#eeffff", "#b0bec5", "#80cbc4", "#f07178", "#f78c6c", "#ffcb6b", "#c3e88d", "#82aaff", "#c792ea", "#89ddff"},
		dashPalette{"#fafafa", "#e7e7e8", "#37474f", "#546e7a", "#00897b", "#e53935", "#ee653f", "#cd7e00", "#779c3d", "#6182b8", "#7c4dff", "#259fa7"}},
	{"ayu", "Ayu",
		dashPalette{"#1f2430", "#2d3443", "#cccac2", "#959ca8", "#ffcc66", "#f28779", "#ffad66", "#ffd173", "#d5ff80", "#73d0ff", "#dfbfff", "#95e6cb"},
		dashPalette{"#fcfcfc", "#e7eaed", "#4e5357", "#717479", "#db780d", "#e65050", "#e0751e", "#c68409", "#74a000", "#3198df", "#a37acc", "#2aa480"}},
	{"night-owl", "Night Owl",
		dashPalette{"#011627", "#1d3b53", "#d6deeb", "#8ca2b8", "#82aaff", "#ef5350", "#f78c6c", "#ecc48d", "#addb67", "#82aaff", "#c792ea", "#7fdbca"},
		dashPalette{"#fbfbfb", "#e0e7ea", "#403f53", "#6a7179", "#4876d6", "#de3d3b", "#aa6c02", "#b98900", "#08916a", "#288ed7", "#994cc3", "#28a197"}},
	{"everforest", "Everforest",
		dashPalette{"#2d353b", "#3d484d", "#ddd0b4", "#9da9a0", "#a7c080", "#e67e80", "#e69875", "#dbbc7f", "#a7c080", "#7fbbb3", "#d699b6", "#83c092"},
		dashPalette{"#fdf6e3", "#e6e2cc", "#414e56", "#667465", "#849700", "#f85552", "#e36c02", "#bf8200", "#849700", "#3a94c5", "#d964b5", "#2b9f75"}},
	{"vitesse", "Vitesse",
		dashPalette{"#121212", "#232323", "#dbd7ca", "#959da5", "#4d9375", "#cb7676", "#d4976c", "#e6cc77", "#4d9375", "#6394bf", "#d9739f", "#5eaab5"},
		dashPalette{"#ffffff", "#eeeeee", "#393a34", "#6b6b6b", "#1c6b48", "#ab5959", "#a65e2b", "#8c6a10", "#1e754f", "#296aa3", "#a13865", "#2f798a"}},
	{"flexoki", "Flexoki",
		dashPalette{"#100f0f", "#282726", "#cecdc3", "#878580", "#da702c", "#d14d41", "#da702c", "#d0a215", "#879a39", "#4385be", "#8b7ec8", "#3aa99f"},
		dashPalette{"#fffcf0", "#e6e4d9", "#100f0f", "#6f6e69", "#bc5215", "#af3029", "#bc5215", "#ad8301", "#66800b", "#205ea6", "#5e409d", "#24837b"}},
}

func dashThemeByID(id string) (dashTheme, bool) {
	for _, t := range dashThemes {
		if t.id == id {
			return t, true
		}
	}
	return dashTheme{}, false
}

func dashThemeOptions() []dashOption {
	out := make([]dashOption, 0, len(dashThemes)+1)
	out = append(out, dashOption{dashThemeTerminal, "Terminal (your terminal's colors)"})
	for _, t := range dashThemes {
		out = append(out, dashOption{t.id, t.label})
	}
	return out
}

// dashApplyTheme repaints the shared dash colours. It returns the canvas
// colours to set on the terminal, nil when the terminal keeps its own.
func dashApplyTheme(id string, dark bool) (background, foreground color.Color) {
	theme, named := dashThemeByID(id)
	if !named {
		theme = dashThemes[0]
	}
	p := theme.light
	if dark {
		p = theme.dark
	}
	dashColorWorking = lipgloss.Color(p.blue)
	dashColorNeedsYou = lipgloss.Color(p.orange)
	dashColorValidate = lipgloss.Color(p.cyan)
	dashColorReview = lipgloss.Color(p.yellow)
	dashColorReady = lipgloss.Color(p.green)
	dashColorMerged = lipgloss.Color(p.purple)
	dashColorFailure = lipgloss.Color(p.red)
	dashColorMuted = lipgloss.Color(p.muted)
	dashColorSelected = lipgloss.Color(p.element)
	dashColorAccent = lipgloss.Color(p.accent)
	dashMuted = lipgloss.NewStyle().Foreground(dashColorMuted)
	blend := lipgloss.Blend1D(5, lipgloss.Color(p.bg), lipgloss.Color(p.text))
	dashRule = lipgloss.NewStyle().Foreground(blend[1])
	dashEdge = lipgloss.NewStyle().Foreground(blend[2])
	if !named {
		return nil, nil
	}
	return lipgloss.Color(p.bg), lipgloss.Color(p.text)
}

func dashStyleTextarea(ta *textarea.Model, dark bool) {
	s := textarea.DefaultStyles(dark)
	for _, st := range []*textarea.StyleState{&s.Focused, &s.Blurred} {
		st.CursorLine = lipgloss.NewStyle()
		st.Text = lipgloss.NewStyle()
		st.Placeholder = dashMuted
		st.EndOfBuffer = dashMuted
		st.Prompt = dashMuted
	}
	s.Cursor.Color = dashColorAccent
	// A blink is a wake-up and a redraw twice a second for as long as a box is open.
	s.Cursor.Blink = false
	ta.SetStyles(s)
}

func dashStyleInput(in *textinput.Model, dark bool) {
	s := textinput.DefaultStyles(dark)
	for _, st := range []*textinput.StyleState{&s.Focused, &s.Blurred} {
		st.Text = lipgloss.NewStyle()
		st.Placeholder = dashMuted
		st.Prompt = dashMuted
	}
	s.Cursor.Color = dashColorAccent
	s.Cursor.Blink = false
	in.SetStyles(s)
}

func (m dashModel) dark() bool {
	switch m.prefs.Appearance {
	case dashAppearanceDark:
		return true
	case dashAppearanceLight:
		return false
	}
	return !m.termLight
}

// applyTheme repaints the dashboard from the saved theme and appearance.
func (m *dashModel) applyTheme() {
	dark := m.dark()
	if m.prefs.Theme == dashThemeTerminal {
		dark = !m.termLight
	}
	m.canvasBG, m.canvasFG = dashApplyTheme(m.prefs.Theme, dark)
	for _, in := range []*textinput.Model{&m.filter, &m.spawnName, &m.addPath, &m.addURL, &m.newChatAgent, &m.settings.input, &m.answer.input} {
		dashStyleInput(in, dark)
	}
	for _, ta := range []*textarea.Model{&m.compose, &m.spawnPrompt, &m.newChatMessage, &m.chatCompose, &m.settings.area} {
		dashStyleTextarea(ta, dark)
	}
}
