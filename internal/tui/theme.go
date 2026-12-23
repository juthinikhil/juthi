package tui

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
)

// Theme defines every color used by the TUI and Glamour markdown renderer.
type Theme struct {
	Name       string
	Accent     lipgloss.Color
	AccentFg   lipgloss.Color
	Secondary  lipgloss.Color
	Green      lipgloss.Color
	GreenFg    lipgloss.Color
	Amber      lipgloss.Color
	AmberFg    lipgloss.Color
	Red        lipgloss.Color
	Text       lipgloss.Color
	Muted      lipgloss.Color
	Border     lipgloss.Color
	BorderFoc  lipgloss.Color
	Surface    lipgloss.Color
	PillBg     lipgloss.Color
	Track      lipgloss.Color
	CodeBg     lipgloss.Color
	CodeFg     lipgloss.Color
	Link       lipgloss.Color
	PromptChar string
}

var themes = map[string]Theme{
	"tokyo": {
		Name:       "tokyo",
		Accent:     lipgloss.Color("#7DCFFF"),
		AccentFg:   lipgloss.Color("#0B1021"),
		Secondary:  lipgloss.Color("#BB9AF7"),
		Green:      lipgloss.Color("#9ECE6A"),
		GreenFg:    lipgloss.Color("#0F1A06"),
		Amber:      lipgloss.Color("#E0AF68"),
		AmberFg:    lipgloss.Color("#1F1505"),
		Red:        lipgloss.Color("#F7768E"),
		Text:       lipgloss.Color("#C0CAF5"),
		Muted:      lipgloss.Color("#7A88CF"),
		Border:     lipgloss.Color("#3B4261"),
		BorderFoc:  lipgloss.Color("#7AA2F7"),
		Surface:    lipgloss.Color("#16161E"),
		PillBg:     lipgloss.Color("#24283B"),
		Track:      lipgloss.Color("#292E42"),
		CodeBg:     lipgloss.Color("#1F2335"),
		CodeFg:     lipgloss.Color("#E0AF68"),
		Link:       lipgloss.Color("#7AA2F7"),
		PromptChar: "❯ ",
	},
	"ocean": {
		Name:       "ocean",
		Accent:     lipgloss.Color("#5CE1E6"),
		AccentFg:   lipgloss.Color("#06131A"),
		Secondary:  lipgloss.Color("#38BDF8"),
		Green:      lipgloss.Color("#4ADE80"),
		GreenFg:    lipgloss.Color("#052E16"),
		Amber:      lipgloss.Color("#FBBF24"),
		AmberFg:    lipgloss.Color("#1F1300"),
		Red:        lipgloss.Color("#F87171"),
		Text:       lipgloss.Color("#E2E8F0"),
		Muted:      lipgloss.Color("#94A3B8"),
		Border:     lipgloss.Color("#334155"),
		BorderFoc:  lipgloss.Color("#38BDF8"),
		Surface:    lipgloss.Color("#0F172A"),
		PillBg:     lipgloss.Color("#1E293B"),
		Track:      lipgloss.Color("#1E293B"),
		CodeBg:     lipgloss.Color("#0F172A"),
		CodeFg:     lipgloss.Color("#FBBF24"),
		Link:       lipgloss.Color("#38BDF8"),
		PromptChar: "❯ ",
	},
	"catppuccin": {
		Name:       "catppuccin",
		Accent:     lipgloss.Color("#CBA6F7"),
		AccentFg:   lipgloss.Color("#11111B"),
		Secondary:  lipgloss.Color("#89B4FA"),
		Green:      lipgloss.Color("#A6E3A1"),
		GreenFg:    lipgloss.Color("#111A10"),
		Amber:      lipgloss.Color("#FAB387"),
		AmberFg:    lipgloss.Color("#231309"),
		Red:        lipgloss.Color("#F38BA8"),
		Text:       lipgloss.Color("#CDD6F4"),
		Muted:      lipgloss.Color("#9399B2"),
		Border:     lipgloss.Color("#45475A"),
		BorderFoc:  lipgloss.Color("#89B4FA"),
		Surface:    lipgloss.Color("#181825"),
		PillBg:     lipgloss.Color("#313244"),
		Track:      lipgloss.Color("#313244"),
		CodeBg:     lipgloss.Color("#1E1E2E"),
		CodeFg:     lipgloss.Color("#FAB387"),
		Link:       lipgloss.Color("#89DCEP"),
		PromptChar: "❯ ",
	},
	"gruvbox": {
		Name:       "gruvbox",
		Accent:     lipgloss.Color("#FABD2F"),
		AccentFg:   lipgloss.Color("#1D2021"),
		Secondary:  lipgloss.Color("#83A598"),
		Green:      lipgloss.Color("#B8BB26"),
		GreenFg:    lipgloss.Color("#1D2021"),
		Amber:      lipgloss.Color("#FE8019"),
		AmberFg:    lipgloss.Color("#1D2021"),
		Red:        lipgloss.Color("#FB4934"),
		Text:       lipgloss.Color("#EBDBB2"),
		Muted:      lipgloss.Color("#A89984"),
		Border:     lipgloss.Color("#504945"),
		BorderFoc:  lipgloss.Color("#FABD2F"),
		Surface:    lipgloss.Color("#1D2021"),
		PillBg:     lipgloss.Color("#3C3836"),
		Track:      lipgloss.Color("#3C3836"),
		CodeBg:     lipgloss.Color("#282828"),
		CodeFg:     lipgloss.Color("#FE8019"),
		Link:       lipgloss.Color("#8EC07C"),
		PromptChar: "❯ ",
	},
	"mono": {
		Name:       "mono",
		Accent:     lipgloss.Color("#F4F4F5"),
		AccentFg:   lipgloss.Color("#09090B"),
		Secondary:  lipgloss.Color("#D4D4D8"),
		Green:      lipgloss.Color("#E4E4E7"),
		GreenFg:    lipgloss.Color("#09090B"),
		Amber:      lipgloss.Color("#A1A1AA"),
		AmberFg:    lipgloss.Color("#09090B"),
		Red:        lipgloss.Color("#FCA5A5"),
		Text:       lipgloss.Color("#E4E4E7"),
		Muted:      lipgloss.Color("#8A8A93"),
		Border:     lipgloss.Color("#3F3F46"),
		BorderFoc:  lipgloss.Color("#E4E4E7"),
		Surface:    lipgloss.Color("#121214"),
		PillBg:     lipgloss.Color("#27272A"),
		Track:      lipgloss.Color("#27272A"),
		CodeBg:     lipgloss.Color("#18181B"),
		CodeFg:     lipgloss.Color("#FAFAFA"),
		Link:       lipgloss.Color("#D4D4D8"),
		PromptChar: "> ",
	},
}

var themeOrder = []string{"tokyo", "ocean", "catppuccin", "gruvbox", "mono"}

func ThemeNames() []string {
	out := make([]string, len(themeOrder))
	copy(out, themeOrder)
	return out
}

func resolveTheme(name string) Theme {
	key := strings.ToLower(strings.TrimSpace(name))
	if t, ok := themes[key]; ok {
		return t
	}
	return themes["tokyo"]
}

type themeStyles struct {
	theme       Theme
	badge       lipgloss.Style
	pill        lipgloss.Style
	pillOn      lipgloss.Style
	pillWarn    lipgloss.Style
	pillSec     lipgloss.Style
	headerBar   lipgloss.Style
	chatPane    lipgloss.Style
	sidePane    lipgloss.Style
	sideTitle   lipgloss.Style
	sideKey     lipgloss.Style
	sideVal     lipgloss.Style
	sideRule    lipgloss.Style
	inputBox    lipgloss.Style
	inputBusy   lipgloss.Style
	confirmBox  lipgloss.Style
	welcomeBox  lipgloss.Style
	youCard     lipgloss.Style
	botCard     lipgloss.Style
	youLabel    lipgloss.Style
	botLabel    lipgloss.Style
	metaLine    lipgloss.Style
	tool        lipgloss.Style
	dim         lipgloss.Style
	err         lipgloss.Style
	think       lipgloss.Style
	footer      lipgloss.Style
	barText     lipgloss.Style
	barTrack    lipgloss.Style
	scrollBadge lipgloss.Style
}

func buildStyles(t Theme) themeStyles {
	return themeStyles{
		theme: t,
		badge: lipgloss.NewStyle().
			Bold(true).
			Foreground(t.AccentFg).
			Background(t.Accent).
			Padding(0, 1),
		pill: lipgloss.NewStyle().
			Foreground(t.Text).
			Background(t.PillBg).
			Padding(0, 1),
		pillOn: lipgloss.NewStyle().
			Bold(true).
			Foreground(t.GreenFg).
			Background(t.Green).
			Padding(0, 1),
		pillWarn: lipgloss.NewStyle().
			Bold(true).
			Foreground(t.AmberFg).
			Background(t.Amber).
			Padding(0, 1),
		pillSec: lipgloss.NewStyle().
			Foreground(t.Secondary).
			Background(t.PillBg).
			Padding(0, 1),
		headerBar: lipgloss.NewStyle().
			Background(t.Surface).
			Foreground(t.Text),
		chatPane: lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(t.Border).
			Padding(0, 1),
		sidePane: lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(t.Border).
			Padding(0, 1),
		sideTitle: lipgloss.NewStyle().
			Bold(true).
			Foreground(t.Accent),
		sideKey: lipgloss.NewStyle().
			Foreground(t.Muted),
		sideVal: lipgloss.NewStyle().
			Foreground(t.Text).
			Bold(true),
		sideRule: lipgloss.NewStyle().
			Foreground(t.Border),
		inputBox: lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(t.BorderFoc).
			Padding(0, 1),
		inputBusy: lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(t.Amber).
			Padding(0, 1),
		confirmBox: lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(t.Amber).
			Foreground(t.Amber).
			Padding(0, 1),
		welcomeBox: lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(t.Border).
			Padding(0, 1),
		youCard: lipgloss.NewStyle().
			Border(lipgloss.ThickBorder(), false, false, false, true).
			BorderForeground(t.Green).
			PaddingLeft(1),
		botCard: lipgloss.NewStyle().
			Border(lipgloss.ThickBorder(), false, false, false, true).
			BorderForeground(t.Accent).
			PaddingLeft(1),
		youLabel: lipgloss.NewStyle().Bold(true).Foreground(t.Green),
		botLabel: lipgloss.NewStyle().Bold(true).Foreground(t.Accent),
		metaLine: lipgloss.NewStyle().Foreground(t.Muted),
		tool:     lipgloss.NewStyle().Foreground(t.Secondary),
		dim:      lipgloss.NewStyle().Foreground(t.Muted),
		err:      lipgloss.NewStyle().Foreground(t.Red).Bold(true),
		think:    lipgloss.NewStyle().Foreground(t.Muted).Italic(true),
		footer: lipgloss.NewStyle().
			Foreground(t.Muted).
			Background(t.Surface).
			Padding(0, 1),
		barText: lipgloss.NewStyle().
			Foreground(t.Text).
			Bold(true),
		barTrack: lipgloss.NewStyle().
			Foreground(t.Track),
		scrollBadge: lipgloss.NewStyle().
			Foreground(t.Accent).
			Background(t.PillBg).
			Padding(0, 1),
	}
}
