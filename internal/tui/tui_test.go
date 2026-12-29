package tui

import (
	"strings"
	"testing"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"
	"juthi/internal/config"
	"juthi/internal/engine"
)

func testConfig(theme string) Config {
	app := config.Default()
	return Config{
		App:            app,
		Preset:         engine.FromConfig(app.Models[0]),
		Think:          "low",
		RAG:            true,
		Ops:            true,
		Pair:           true,
		PairThinkerKey: "gemma4-26b",
		PairBuilderKey: "desktop-9b",
		UseTools:       true,
		MaxTokens:      2048,
		Temperature:    0.3,
		Endpoint:       "http://127.0.0.1:18080",
		Theme:          theme,
	}
}

func TestThemesAndMarkdown(t *testing.T) {
	for _, name := range ThemeNames() {
		m := New(testConfig(name))
		m.width, m.height = 120, 34
		m.relayout()
		if m.styles.theme.Name != name {
			t.Fatalf("expected theme %q, got %q", name, m.styles.theme.Name)
		}
		md := m.renderMarkdown("# Title\n\n- bullet with `code`\n\n```go\nfmt.Println(\"hi\")\n```")
		if md == "" {
			t.Fatalf("empty markdown output for theme %q", name)
		}
		v := m.View()
		if !utf8.ValidString(v) {
			t.Fatalf("invalid UTF-8 in View() for theme %q", name)
		}
	}
}

func TestNarrowAndTruncateUTF8(t *testing.T) {
	s := "Enter send · Alt+Enter newline · 🚀 test"
	out := truncateRunes(s, 14)
	if !utf8.ValidString(out) {
		t.Fatalf("truncateRunes produced invalid UTF-8: %q", out)
	}
	if len([]rune(out)) != 14 {
		t.Fatalf("expected 14 runes, got %d (%q)", len([]rune(out)), out)
	}

	m := New(testConfig("tokyo"))
	m.width, m.height = 60, 18
	m.relayout()
	v := m.View()
	if !utf8.ValidString(v) {
		t.Fatalf("invalid UTF-8 in narrow View()")
	}
}

func TestClearAndLiveThemeSwitch(t *testing.T) {
	m := New(testConfig("tokyo"))
	m.width, m.height = 110, 30
	m.relayout()
	m.appendPlain("hello")
	m.appendMarkdown("**world**")

	if _, err := m.applyTheme("catppuccin", false); err != nil {
		t.Fatalf("applyTheme failed: %v", err)
	}
	if m.styles.theme.Name != "catppuccin" {
		t.Fatalf("expected catppuccin, got %s", m.styles.theme.Name)
	}
	if !strings.Contains(m.View(), "catppuccin") {
		t.Fatalf("expected active theme name in View()")
	}

	um, _ := m.handleSlash("/clear")
	if len(um.history) != len(um.wrapped) {
		t.Fatalf("history/wrapped mismatch after /clear: %d vs %d", len(um.history), len(um.wrapped))
	}
	if um.lastPrompt != 0 || um.lastTokRate != 0 {
		t.Fatalf("expected reset stats after /clear")
	}
	if um.wrappedJoined != strings.Join(um.wrapped, "\n") {
		t.Fatalf("wrappedJoined out of sync after /clear")
	}
	um.appendPlain("line 1")
	um.appendMarkdown("`code`")
	if um.wrappedJoined != strings.Join(um.wrapped, "\n") {
		t.Fatalf("wrappedJoined out of sync after appends")
	}

	res, _ := um.Update(tea.WindowSizeMsg{Width: 132, Height: 40})
	rm := res.(Model)
	if rm.width != 132 || rm.height != 40 {
		t.Fatalf("window resize failed")
	}
	if rm.wrappedJoined != strings.Join(rm.wrapped, "\n") {
		t.Fatalf("wrappedJoined out of sync after resize")
	}
}

func TestAsyncStartupState(t *testing.T) {
	cfg := testConfig("tokyo")
	cfg.Endpoint = ""
	m := New(cfg)
	m.width, m.height = 120, 34
	m.relayout()
	if !m.startingEngine || !m.busy {
		t.Fatalf("expected startingEngine and busy when Endpoint is empty")
	}
	if !strings.Contains(m.View(), "starting engine") {
		t.Fatalf("expected view to indicate starting engine")
	}
	res, _ := m.Update(engineReadyMsg{preset: cfg.Preset, endpoint: "http://127.0.0.1:18080", vram: "3500 MiB, 4096 MiB"})
	rm := res.(Model)
	if rm.startingEngine || rm.busy || rm.cfg.Endpoint != "http://127.0.0.1:18080" {
		t.Fatalf("expected engineReadyMsg to transition out of starting state")
	}
}

func TestParseReviewVerdict(t *testing.T) {
	cases := []struct {
		in      string
		verdict string
		detail  string
	}{
		{"FIX: rerun python3 /tmp/a.py", "fix", "rerun python3 /tmp/a.py"},
		{"  fix: edit line 10  ", "fix", "edit line 10"},
		{"DONE: smoke check returned 4", "done", "smoke check returned 4"},
		{"done: all good", "done", "all good"},
		{"Looks completely fine.", "done", "Looks completely fine."},
	}
	for _, tc := range cases {
		v, d := ParseReviewVerdict(tc.in)
		if v != tc.verdict || d != tc.detail {
			t.Fatalf("ParseReviewVerdict(%q) = (%q, %q), want (%q, %q)", tc.in, v, d, tc.verdict, tc.detail)
		}
	}
}

func TestPaletteAndToolFormatting(t *testing.T) {
	all := filterCommands("/")
	if len(all) == 0 || len(all) > 8 {
		t.Fatalf("expected 1..8 slash commands for '/', got %d", len(all))
	}
	sw := filterCommands("/sw")
	if len(sw) == 0 || sw[0].Name != "/swap" {
		t.Fatalf("expected /swap first for '/sw', got %+v", sw)
	}
	if len(filterCommands("/swap now")) != 0 {
		t.Fatalf("expected empty palette once arguments start")
	}

	got := formatToolCall("write_file", `{"path":"/tmp/a.py","content":"print(1)"}`)
	if got != "+ write  /tmp/a.py (8 B)" {
		t.Fatalf("unexpected write_file format: %q", got)
	}
	if !strings.HasPrefix(formatToolCall("bash", `{"command":"ls -la"}`), "$ bash   ls -la") {
		t.Fatalf("unexpected bash format")
	}
	if formatToolResult("line1\nline2\nline3") != "  └ line1 (+2 lines)" {
		t.Fatalf("unexpected tool result format: %q", formatToolResult("line1\nline2\nline3"))
	}
}

func TestModeCycleAndDefaultSidebarHidden(t *testing.T) {
	m := New(testConfig("ocean"))
	m.width, m.height = 120, 34
	m.relayout()
	if m.showSide {
		t.Fatalf("expected sidebar hidden by default in OpenCode layout")
	}
	if m.activeMode() != "pair" {
		t.Fatalf("expected initial mode pair, got %s", m.activeMode())
	}
	res, _ := m.Update(tea.KeyMsg{Type: tea.KeyTab})
	m = res.(Model)
	if m.activeMode() != "build" || m.cfg.Pair || !m.cfg.UseTools {
		t.Fatalf("expected build mode after 1st Tab, got %s", m.activeMode())
	}
	res, _ = m.Update(tea.KeyMsg{Type: tea.KeyTab})
	m = res.(Model)
	if m.activeMode() != "plan" || m.cfg.Pair || m.cfg.UseTools {
		t.Fatalf("expected plan mode after 2nd Tab, got %s", m.activeMode())
	}
	res, _ = m.Update(tea.KeyMsg{Type: tea.KeyTab})
	m = res.(Model)
	if m.activeMode() != "pair" || !m.cfg.Pair || !m.cfg.UseTools {
		t.Fatalf("expected pair mode after 3rd Tab, got %s", m.activeMode())
	}
}
