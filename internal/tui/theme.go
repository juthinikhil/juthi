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
	Subtle     lipgloss.Color
	Border     lipgloss.Color
	BorderFoc  lipgloss.Color
	Surface    lipgloss.Color
	Panel      lipgloss.Color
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
		Subtle:     lipgloss.Color("#565F89"),
		Border:     lipgloss.Color("#3B4261"),
		BorderFoc:  lipgloss.Color("#7AA2F7"),
		Surface:    lipgloss.Color("#16161E"),
		Panel:      lipgloss.Color("#1A1B26"),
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
		Secondary:  lipgloss.Color("#A78BFA"),
		Green:      lipgloss.Color("#4ADE80"),
		GreenFg:    lipgloss.Color("#052E16"),
		Amber:      lipgloss.Color("#FBBF24"),
		AmberFg:    lipgloss.Color("#1F1300"),
		Red:        lipgloss.Color("#F87171"),
		Text:       lipgloss.Color("#E2E8F0"),
		Muted:      lipgloss.Color("#94A3B8"),
		Subtle:     lipgloss.Color("#64748B"),
		Border:     lipgloss.Color("#334155"),
		BorderFoc:  lipgloss.Color("#38BDF8"),
		Surface:    lipgloss.Color("#0F172A"),
		Panel:      lipgloss.Color("#131D33"),
		PillBg:     lipgloss.Color("#1E293B"),
		Track:      lipgloss.Color("#1E293B"),
		CodeBg:     lipgloss.Color("#0F172A"),
		CodeFg:     lipgloss.Color("#FBBF24"),
		Link:       lipgloss.Color("#38BDF8"),
		PromptChar: "❯ ",
	},
	"catppuccin": {
		Name:       "catppuccin",
		Accent:     lipgloss.Color("#89B4FA"),
		AccentFg:   lipgloss.Color("#11111B"),
		Secondary:  lipgloss.Color("#CBA6F7"),
		Green:      lipgloss.Color("#A6E3A1"),
		GreenFg:    lipgloss.Color("#111A10"),
		Amber:      lipgloss.Color("#FAB387"),
		AmberFg:    lipgloss.Color("#231309"),
		Red:        lipgloss.Color("#F38BA8"),
		Text:       lipgloss.Color("#CDD6F4"),
		Muted:      lipgloss.Color("#9399B2"),
		Subtle:     lipgloss.Color("#6C7086"),
		Border:     lipgloss.Color("#45475A"),
		BorderFoc:  lipgloss.Color("#89B4FA"),
		Surface:    lipgloss.Color("#181825"),
		Panel:      lipgloss.Color("#1E1E2E"),
		PillBg:     lipgloss.Color("#313244"),
		Track:      lipgloss.Color("#313244"),
		CodeBg:     lipgloss.Color("#1E1E2E"),
		CodeFg:     lipgloss.Color("#FAB387"),
		Link:       lipgloss.Color("#89DCEP"),
		PromptChar: "❯ ",
	},
	"gruvbox": {
		Name:       "gruvbox",
		Accent:     lipgloss.Color("#83A598"),
		AccentFg:   lipgloss.Color("#1D2021"),
		Secondary:  lipgloss.Color("#D3869B"),
		Green:      lipgloss.Color("#B8BB26"),
		GreenFg:    lipgloss.Color("#1D2021"),
		Amber:      lipgloss.Color("#FABD2F"),
		AmberFg:    lipgloss.Color("#1D2021"),
		Red:        lipgloss.Color("#FB4934"),
		Text:       lipgloss.Color("#EBDBB2"),
		Muted:      lipgloss.Color("#A89984"),
		Subtle:     lipgloss.Color("#7C6F64"),
		Border:     lipgloss.Color("#504945"),
		BorderFoc:  lipgloss.Color("#FABD2F"),
		Surface:    lipgloss.Color("#1D2021"),
		Panel:      lipgloss.Color("#282828"),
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
		Subtle:     lipgloss.Color("#52525B"),
		Border:     lipgloss.Color("#3F3F46"),
		BorderFoc:  lipgloss.Color("#E4E4E7"),
		Surface:    lipgloss.Color("#121214"),
		Panel:      lipgloss.Color("#18181B"),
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
	theme        Theme
	topBar       lipgloss.Style
	brand        lipgloss.Style
	statusBar    lipgloss.Style
	sidePane     lipgloss.Style
	sideTitle    lipgloss.Style
	sideKey      lipgloss.Style
	sideVal      lipgloss.Style
	sideRule     lipgloss.Style
	homeTitle    lipgloss.Style
	homeSub      lipgloss.Style
	homeKey      lipgloss.Style
	composer     lipgloss.Style
	composerBusy lipgloss.Style
	confirmBox   lipgloss.Style
	paletteBox   lipgloss.Style
	paletteItem  lipgloss.Style
	paletteSel   lipgloss.Style
	paletteDesc  lipgloss.Style
	userCard     lipgloss.Style
	thinkerCard  lipgloss.Style
	builderCard  lipgloss.Style
	reviewDone   lipgloss.Style
	reviewFix    lipgloss.Style
	userLabel    lipgloss.Style
	thinkerLabel lipgloss.Style
	builderLabel lipgloss.Style
	modePair     lipgloss.Style
	modeBuild    lipgloss.Style
	modePlan     lipgloss.Style
	metaLine     lipgloss.Style
	toolLine     lipgloss.Style
	toolOut      lipgloss.Style
	dim          lipgloss.Style
	subtle       lipgloss.Style
	err          lipgloss.Style
	think        lipgloss.Style
	barText      lipgloss.Style
	barTrack     lipgloss.Style
	scrollBadge  lipgloss.Style
	okDot        lipgloss.Style
	offDot       lipgloss.Style
}

func buildStyles(t Theme) themeStyles {
	return themeStyles{
		theme: t,
		topBar: lipgloss.NewStyle().
			Foreground(t.Muted).
			Padding(0, 2),
		brand: lipgloss.NewStyle().
			Bold(true).
			Foreground(t.Text),
		statusBar: lipgloss.NewStyle().
			Foreground(t.Muted).
			Background(t.Surface).
			Padding(0, 2),
		sidePane: lipgloss.NewStyle().
			Border(lipgloss.NormalBorder(), false, false, false, true).
			BorderForeground(t.Border).
			Padding(0, 2),
		sideTitle: lipgloss.NewStyle().
			Bold(true).
			Foreground(t.Text),
		sideKey: lipgloss.NewStyle().
			Foreground(t.Subtle),
		sideVal: lipgloss.NewStyle().
			Foreground(t.Text),
		sideRule: lipgloss.NewStyle().
			Foreground(t.Border),
		homeTitle: lipgloss.NewStyle().
			Bold(true).
			Foreground(t.Text),
		homeSub: lipgloss.NewStyle().
			Foreground(t.Muted),
		homeKey: lipgloss.NewStyle().
			Foreground(t.Text).
			Bold(true),
		composer: lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(t.Border).
			Background(t.Panel).
			Padding(0, 1),
		composerBusy: lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(t.Amber).
			Background(t.Panel).
			Padding(0, 1),
		confirmBox: lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(t.Amber).
			Background(t.Panel).
			Foreground(t.Amber).
			Padding(0, 1),
		paletteBox: lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(t.Border).
			Background(t.Surface).
			Padding(0, 1),
		paletteItem: lipgloss.NewStyle().
			Foreground(t.Text),
		paletteSel: lipgloss.NewStyle().
			Bold(true).
			Foreground(t.AccentFg).
			Background(t.Accent),
		paletteDesc: lipgloss.NewStyle().
			Foreground(t.Muted),
		userCard: lipgloss.NewStyle().
			Border(lipgloss.ThickBorder(), false, false, false, true).
			BorderForeground(t.BorderFoc).
			Padding(0, 1).
			Foreground(t.Text),
		thinkerCard: lipgloss.NewStyle().
			Border(lipgloss.ThickBorder(), false, false, false, true).
			BorderForeground(t.Secondary).
			Padding(0, 1),
		builderCard: lipgloss.NewStyle().
			Border(lipgloss.ThickBorder(), false, false, false, true).
			BorderForeground(t.Accent).
			Padding(0, 1),
		reviewDone: lipgloss.NewStyle().
			Border(lipgloss.ThickBorder(), false, false, false, true).
			BorderForeground(t.Green).
			Foreground(t.Green).
			Padding(0, 1),
		reviewFix: lipgloss.NewStyle().
			Border(lipgloss.ThickBorder(), false, false, false, true).
			BorderForeground(t.Amber).
			Foreground(t.Amber).
			Padding(0, 1),
		userLabel: lipgloss.NewStyle().
			Bold(true).
			Foreground(t.BorderFoc),
		thinkerLabel: lipgloss.NewStyle().
			Bold(true).
			Foreground(t.Secondary),
		builderLabel: lipgloss.NewStyle().
			Bold(true).
			Foreground(t.Accent),
		modePair: lipgloss.NewStyle().
			Bold(true).
			Foreground(t.Secondary),
		modeBuild: lipgloss.NewStyle().
			Bold(true).
			Foreground(t.Accent),
		modePlan: lipgloss.NewStyle().
			Bold(true).
			Foreground(t.Amber),
		metaLine: lipgloss.NewStyle().Foreground(t.Subtle),
		toolLine: lipgloss.NewStyle().Foreground(t.Muted),
		toolOut:  lipgloss.NewStyle().Foreground(t.Subtle),
		dim:      lipgloss.NewStyle().Foreground(t.Muted),
		subtle:   lipgloss.NewStyle().Foreground(t.Subtle),
		err:      lipgloss.NewStyle().Foreground(t.Red).Bold(true),
		think:    lipgloss.NewStyle().Foreground(t.Subtle).Italic(true),
		barText: lipgloss.NewStyle().
			Foreground(t.Text).
			Bold(true),
		barTrack: lipgloss.NewStyle().
			Foreground(t.Track),
		scrollBadge: lipgloss.NewStyle().
			Foreground(t.Accent),
		okDot:  lipgloss.NewStyle().Foreground(t.Green),
		offDot: lipgloss.NewStyle().Foreground(t.Red),
	}
}
