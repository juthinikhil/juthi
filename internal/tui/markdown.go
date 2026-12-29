package tui

import (
	"strings"

	"github.com/charmbracelet/glamour"
	"github.com/charmbracelet/glamour/ansi"
	"github.com/charmbracelet/glamour/styles"
)

type glamourCache struct {
	renderer *glamour.TermRenderer
	width    int
	theme    string
}

func strPtr(s string) *string { return &s }
func uintPtr(u uint) *uint    { return &u }

// juthiMDStyle adapts glamour's dark style to the active TUI theme and removes
// the outer margin so rendered markdown fits cleanly inside the role block.
func juthiMDStyle(t Theme) ansi.StyleConfig {
	s := styles.DarkStyleConfig
	text := strPtr(string(t.Text))
	accent := strPtr(string(t.Accent))
	secondary := strPtr(string(t.Secondary))
	codeFg := strPtr(string(t.CodeFg))
	codeBg := strPtr(string(t.CodeBg))
	link := strPtr(string(t.Link))
	muted := strPtr(string(t.Muted))

	s.Document.Margin = uintPtr(0)
	s.Document.Color = text
	s.Heading.Color = accent
	s.H1.Color = accent
	s.H1.BackgroundColor = nil
	s.H1.Prefix = ""
	s.H1.Suffix = ""
	for _, h := range []*ansi.StyleBlock{&s.H2, &s.H3, &s.H4, &s.H5, &s.H6} {
		h.Color = accent
		h.Prefix = ""
		h.Suffix = ""
	}
	s.Code.Color = codeFg
	s.Code.BackgroundColor = codeBg
	s.CodeBlock.Margin = uintPtr(0)
	s.CodeBlock.BackgroundColor = codeBg
	s.BlockQuote.Color = muted
	s.List.LevelIndent = 2
	s.Link.Color = link
	s.LinkText.Color = link
	s.Strong.Color = secondary
	return s
}

// renderMarkdown renders a completed reply once (streaming stays raw).
// The renderer is cached per width+theme; on failure raw text is used.
func (m *Model) renderMarkdown(content string) string {
	width := m.vp.Width - 4 // thick left accent bar + horizontal padding
	if width < 20 {
		width = 20
	}
	if m.md == nil || m.md.width != width || m.md.theme != m.styles.theme.Name {
		r, err := glamour.NewTermRenderer(
			glamour.WithStyles(juthiMDStyle(m.styles.theme)),
			glamour.WithWordWrap(width),
		)
		if err != nil {
			return content
		}
		m.md = &glamourCache{
			renderer: r,
			width:    width,
			theme:    m.styles.theme.Name,
		}
	}
	out, err := m.md.renderer.Render(content)
	if err != nil {
		return content
	}
	return strings.Trim(out, "\n")
}
