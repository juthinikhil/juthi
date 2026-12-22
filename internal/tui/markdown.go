package tui

import (
	"strings"

	"github.com/charmbracelet/glamour"
	"github.com/charmbracelet/glamour/ansi"
	"github.com/charmbracelet/glamour/styles"
)

func strPtr(s string) *string { return &s }
func uintPtr(u uint) *uint    { return &u }

// juthiMDStyle adapts glamour's dark style to the TUI palette and removes the
// document margin so rendered markdown fits inside the chat card.
func juthiMDStyle() ansi.StyleConfig {
	s := styles.DarkStyleConfig
	text := strPtr("#E2E8F0")
	accent := strPtr("#5CE1E6")
	amber := strPtr("#FBBF24")
	blue := strPtr("#38BDF8")
	surface := strPtr("#0F172A")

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
	s.Code.Color = amber
	s.Code.BackgroundColor = surface
	s.Link.Color = blue
	s.LinkText.Color = blue
	return s
}

// renderMarkdown renders a completed assistant reply once (streaming stays
// raw). The renderer is cached per width; on failure the raw text is used.
func (m *Model) renderMarkdown(content string) string {
	width := m.vp.Width - 2 // card left border + padding
	if width < 20 {
		width = 20
	}
	if m.md == nil || m.mdWidth != width {
		r, err := glamour.NewTermRenderer(
			glamour.WithStyles(juthiMDStyle()),
			glamour.WithWordWrap(width),
		)
		if err != nil {
			return content
		}
		m.md = r
		m.mdWidth = width
	}
	out, err := m.md.Render(content)
	if err != nil {
		return content
	}
	return strings.Trim(out, "\n")
}
