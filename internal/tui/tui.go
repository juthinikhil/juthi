package tui

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/textarea"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/glamour"
	"github.com/charmbracelet/lipgloss"

	"juthi/internal/client"
	"juthi/internal/config"
	"juthi/internal/engine"
	"juthi/internal/rag"
	"juthi/internal/session"
	"juthi/internal/tools"
)

type Config struct {
	App          config.Config
	Preset       engine.Preset
	Think        string
	Ops          bool
	RAG          bool
	UseTools     bool
	ShowThinking bool
	AutoYes      bool
	MaxTokens    int
	Temperature  float64
	SystemExtra  string
	ResumeName   string
	Endpoint     string
	RagIndex     *rag.Index
}

func BuildSystem(cfg Config) string {
	cwd, err := os.Getwd()
	if err != nil {
		cwd = "."
	}
	var sb strings.Builder
	if cfg.SystemExtra != "" {
		sb.WriteString(cfg.SystemExtra)
	} else {
		sb.WriteString(cfg.App.SystemPrompt)
	}
	fmt.Fprintf(&sb, "\nCWD: %s", cwd)
	if cfg.Preset.Harmony {
		fmt.Fprintf(&sb, "\nReasoning: %s", cfg.Think)
		if cfg.UseTools {
			sb.WriteString("\nUse ONLY these tools (never container.exec or repo_browser): read_file(path,start_line?,end_line?), write_file(path,content), edit_file(path,old_text,new_text), bash(command), search_kb(query,top_k?).")
		}
	}
	if cfg.Ops && cfg.App.OpsContext != "" {
		sb.WriteString("\n")
		sb.WriteString(cfg.App.OpsContext)
	}
	return sb.String()
}

func NormalizeThink(raw string, p engine.Preset) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "off", "none":
		if p.Harmony {
			return "low"
		}
		return "none"
	case "low":
		return "low"
	case "med", "medium":
		return "medium"
	case "high":
		return "high"
	default:
		return p.DefaultThink
	}
}

type streamTokenMsg struct {
	text      string
	reasoning bool
}

type renderTickMsg struct{}

type vramMsg string

func vramCmd() tea.Msg { return vramMsg(engine.VRAMUsage()) }

type turnStatusMsg struct {
	line string
}

type confirmReqMsg struct {
	command string
	reply   chan bool
}

type turnDoneMsg struct {
	messages []map[string]any
	err      error
}

type engineReadyMsg struct {
	preset   engine.Preset
	endpoint string
	vram     string
	err      error
}

type indexDoneMsg struct {
	idx *rag.Index
	dur time.Duration
	err error
}

type streamEvent struct {
	kind     string // "tok", "think", "status", "confirm", "done"
	text     string
	command  string
	reply    chan bool
	messages []map[string]any
	err      error
}

// All mutable UI fields are value-safe (no strings.Builder on Model!)
type Model struct {
	cfg       Config
	messages  []map[string]any
	history   []string
	wrapped   []string
	wrapWidth int
	md        *glamour.TermRenderer
	mdWidth   int
	vp        viewport.Model
	input    textarea.Model
	spin     spinner.Model
	width    int
	height   int
	busy     bool
	vram     string
	showSide bool

	streamBuf     string
	liveThink     string
	lastRender    time.Time
	renderPending bool
	cwdBase       string
	cancelFn      context.CancelFunc
	events        chan streamEvent

	promptHist  []string
	histIdx     int
	lastReply   string
	lastPrompt  int
	lastTokRate float64
	sessionName string

	pendingConfirm *confirmReqMsg
}

var (
	// Palette
	colAccent  = lipgloss.Color("#5CE1E6")
	colGreen   = lipgloss.Color("#4ADE80")
	colBlue    = lipgloss.Color("#38BDF8")
	colAmber   = lipgloss.Color("#FBBF24")
	colRed     = lipgloss.Color("#F87171")
	colMuted   = lipgloss.Color("#64748B")
	colBorder  = lipgloss.Color("#334155")
	colSurface = lipgloss.Color("#0F172A")
	colPillBg  = lipgloss.Color("#1E293B")
	colText    = lipgloss.Color("#E2E8F0")

	badgeStyle = lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#06131A")).
			Background(colAccent).
			Padding(0, 1)

	pillStyle = lipgloss.NewStyle().
			Foreground(colText).
			Background(colPillBg).
			Padding(0, 1)

	pillOnStyle = lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#052E16")).
			Background(colGreen).
			Padding(0, 1)

	pillWarnStyle = lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#1F1300")).
			Background(colAmber).
			Padding(0, 1)

	chatPaneStyle = lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(colBorder).
			Padding(0, 1)

	sidePaneStyle = lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(colBorder).
			Padding(0, 1)

	sideTitleStyle = lipgloss.NewStyle().
			Bold(true).
			Foreground(colAccent)

	sideKeyStyle = lipgloss.NewStyle().
			Foreground(colMuted)

	sideValStyle = lipgloss.NewStyle().
			Foreground(colText).
			Bold(true)

	inputBoxStyle = lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(colBlue).
			Padding(0, 1)

	confirmBoxStyle = lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(colAmber).
			Foreground(lipgloss.Color("#FDE68A")).
			Padding(0, 1)

	youCardStyle = lipgloss.NewStyle().
			Border(lipgloss.NormalBorder(), false, false, false, true).
			BorderForeground(colGreen).
			PaddingLeft(1)

	botCardStyle = lipgloss.NewStyle().
			Border(lipgloss.NormalBorder(), false, false, false, true).
			BorderForeground(colAccent).
			PaddingLeft(1)

	youLabelStyle = lipgloss.NewStyle().Bold(true).Foreground(colGreen)
	botLabelStyle = lipgloss.NewStyle().Bold(true).Foreground(colAccent)
	toolStyle     = lipgloss.NewStyle().Foreground(colBlue)
	dimStyle      = lipgloss.NewStyle().Foreground(colMuted)
	errStyle      = lipgloss.NewStyle().Foreground(colRed).Bold(true)
	thinkStyle    = lipgloss.NewStyle().Foreground(colMuted).Italic(true)
	footerStyle   = lipgloss.NewStyle().Foreground(colMuted).Background(colSurface).Padding(0, 1)
)

func New(cfg Config) Model {
	ta := textarea.New()
	ta.Placeholder = "Message juthi... (Enter send · Alt+Enter newline · /help)"
	ta.Focus()
	ta.SetHeight(2)
	ta.ShowLineNumbers = false
	ta.CharLimit = 8000

	vp := viewport.New(76, 18)

	sp := spinner.New()
	sp.Spinner = spinner.Dot
	sp.Style = lipgloss.NewStyle().Foreground(colAccent)

	msgs := []map[string]any{
		{"role": "system", "content": BuildSystem(cfg)},
	}

	cwd, _ := os.Getwd()
	m := Model{
		cfg:         cfg,
		messages:    msgs,
		vp:          vp,
		input:       ta,
		spin:        sp,
		vram:        "…",
		cwdBase:     filepath.Base(cwd),
		showSide:    true,
		histIdx:     -1,
		sessionName: "unsaved",
	}

	if cfg.ResumeName != "" {
		if saved, err := session.Load(cfg.ResumeName); err == nil {
			m.messages = saved.Messages
			m.sessionName = saved.Name
			for _, msg := range saved.Messages {
				role, _ := msg["role"].(string)
				content, _ := msg["content"].(string)
				if role == "user" && content != "" {
					m.append(youCardStyle.Render(youLabelStyle.Render("you") + "\n" + shortPreview(content, 240)))
				} else if role == "assistant" && content != "" {
					m.append(botCardStyle.Render(botLabelStyle.Render("juthi") + "\n" + m.renderMarkdown(content)))
					m.lastReply = content
				}
			}
			m.append(dimStyle.Render(fmt.Sprintf("Resumed `%s` (%d msgs)", saved.Name, len(saved.Messages))))
		} else {
			m.append(errStyle.Render(err.Error()))
		}
	} else {
		m.append(dimStyle.Render("Welcome to juthi · Direct CUDA engine + BM25 RAG · /help for all commands"))
	}
	return m
}

func (m Model) Init() tea.Cmd {
	return tea.Batch(textarea.Blink, m.spin.Tick, vramCmd)
}

func wrapLine(line string, width int) string {
	if width > 4 {
		return lipgloss.NewStyle().Width(width).Render(line)
	}
	return line
}

func (m *Model) append(line string) {
	m.history = append(m.history, line)
	if m.wrapWidth != m.vp.Width {
		m.rewrap()
	} else {
		m.wrapped = append(m.wrapped, wrapLine(line, m.vp.Width))
	}
	m.renderViewport()
}

// rewrap wraps each history block once; per-token renders then only wrap the
// active stream instead of the whole conversation (O(history) -> O(stream)).
func (m *Model) rewrap() {
	m.wrapped = make([]string, len(m.history))
	for i, line := range m.history {
		m.wrapped[i] = wrapLine(line, m.vp.Width)
	}
	m.wrapWidth = m.vp.Width
}

func (m *Model) renderViewport() {
	if m.wrapWidth != m.vp.Width || len(m.wrapped) != len(m.history) {
		m.rewrap()
	}
	parts := make([]string, 0, len(m.wrapped)+2)
	parts = append(parts, m.wrapped...)
	if m.busy {
		if m.liveThink != "" && m.cfg.ShowThinking {
			parts = append(parts, wrapLine(thinkStyle.Render("think · "+m.liveThink), m.vp.Width))
		}
		if m.streamBuf != "" {
			parts = append(parts, wrapLine(botCardStyle.Render(botLabelStyle.Render("juthi")+"\n"+m.streamBuf+"▍"), m.vp.Width))
		}
	}
	m.vp.SetContent(strings.Join(parts, "\n"))
	m.vp.GotoBottom()
}

func (m *Model) relayout() {
	if m.width <= 0 || m.height <= 0 {
		return
	}
	sideW := 0
	if m.showSide && m.width >= 96 {
		sideW = 28
	}
	chatOuterW := m.width - sideW
	if sideW > 0 {
		chatOuterW-- // 1-col gap
	}
	if chatOuterW < 24 {
		chatOuterW = 24
	}
	// Reserve: header(1) + body borders(2) + input box(4) + status/footer(1) = 8
	bodyH := m.height - 8
	if bodyH < 6 {
		bodyH = 6
	}
	m.vp.Width = max(16, chatOuterW-4)
	m.vp.Height = bodyH
	m.input.SetWidth(max(16, m.width-6))
	m.renderViewport()
}

func waitEvent(ch chan streamEvent) tea.Cmd {
	return func() tea.Msg {
		ev, ok := <-ch
		if !ok {
			return turnDoneMsg{}
		}
		switch ev.kind {
		case "tok":
			return streamTokenMsg{text: ev.text}
		case "think":
			return streamTokenMsg{text: ev.text, reasoning: true}
		case "status":
			return turnStatusMsg{line: ev.text}
		case "confirm":
			return confirmReqMsg{command: ev.command, reply: ev.reply}
		default:
			return turnDoneMsg{messages: ev.messages, err: ev.err}
		}
	}
}

func (m *Model) startTurn(userText string) tea.Cmd {
	m.promptHist = append(m.promptHist, userText)
	m.histIdx = -1
	m.busy = true
	m.streamBuf = ""
	m.liveThink = ""
	m.lastRender = time.Time{}
	m.renderPending = false
	m.append("")
	m.append(youCardStyle.Render(youLabelStyle.Render("you") + "\n" + userText))

	promptText := userText
	if m.cfg.RAG && m.cfg.RagIndex != nil {
		hits := m.cfg.RagIndex.Search(userText, 3)
		if len(hits) > 0 {
			var src []string
			for _, h := range hits {
				src = append(src, fmt.Sprintf("%s:L%d-%d", filepath.Base(h.Chunk.Source), h.Chunk.StartLine, h.Chunk.EndLine))
			}
			m.append(dimStyle.Render("rag · " + strings.Join(src, "  ")))
			ctxText := rag.FormatHits(hits)
			if len(ctxText) > 3600 {
				ctxText = ctxText[:3600]
			}
			promptText = fmt.Sprintf("<kb_context>\n%s\n</kb_context>\n\n%s", ctxText, userText)
		}
	}

	m.messages = append(m.messages, map[string]any{"role": "user", "content": promptText})

	ctx, cancel := context.WithCancel(context.Background())
	m.cancelFn = cancel
	ch := make(chan streamEvent, 128)
	m.events = ch

	cfg := m.cfg
	msgs := make([]map[string]any, len(m.messages))
	copy(msgs, m.messages)

	go func() {
		defer close(ch)
		schemas := tools.Schemas()
		for step := 0; step < 12; step++ {
			res, err := client.StreamChat(
				ctx,
				cfg.Endpoint,
				cfg.Preset.ID,
				cfg.Preset.Harmony,
				msgs,
				schemas,
				cfg.UseTools,
				cfg.Think,
				cfg.MaxTokens,
				cfg.Temperature,
				client.Callbacks{
					OnContent:   func(t string) { ch <- streamEvent{kind: "tok", text: t} },
					OnReasoning: func(t string) { ch <- streamEvent{kind: "think", text: t} },
				},
			)
			if err != nil {
				ch <- streamEvent{kind: "done", err: err}
				return
			}
			ch <- streamEvent{
				kind: "status",
				text: fmt.Sprintf("[%.2fs | %.1f tok/s | in=%d out=%d]", res.Elapsed.Seconds(), res.TokPerSec, res.PromptTokens, res.OutputTokens),
			}
			if len(res.ToolCalls) == 0 {
				msgs = append(msgs, map[string]any{"role": "assistant", "content": res.Content})
				ch <- streamEvent{kind: "done", messages: msgs}
				return
			}

			var tcJSON []map[string]any
			for _, tc := range res.ToolCalls {
				tcJSON = append(tcJSON, map[string]any{
					"id":   tc.ID,
					"type": "function",
					"function": map[string]any{
						"name":      tc.Name,
						"arguments": tc.Arguments,
					},
				})
			}

			if cfg.Preset.Harmony {
				assistantText := res.Content
				if assistantText == "" {
					var sb strings.Builder
					for _, tc := range res.ToolCalls {
						fmt.Fprintf(&sb, "calling %s(%s)\n", tc.Name, tc.Arguments)
					}
					assistantText = sb.String()
				}
				msgs = append(msgs, map[string]any{"role": "assistant", "content": assistantText})
			} else {
				var cVal any = res.Content
				if res.Content == "" {
					cVal = nil
				}
				msgs = append(msgs, map[string]any{"role": "assistant", "content": cVal, "tool_calls": tcJSON})
			}

			for _, tc := range res.ToolCalls {
				ch <- streamEvent{kind: "status", text: "→ " + tc.Name + "(" + shortPreview(tc.Arguments, 90) + ")"}
				out := ""
				if tc.Name == "bash" && !cfg.AutoYes {
					var parsed struct {
						Command string `json:"command"`
					}
					_ = json.Unmarshal([]byte(tc.Arguments), &parsed)
					reply := make(chan bool, 1)
					ch <- streamEvent{kind: "confirm", command: parsed.Command, reply: reply}
					allowed := <-reply
					if !allowed {
						out = "cancelled by user"
					} else {
						out = tools.Execute(tc.Name, tc.Arguments, cfg.RagIndex)
					}
				} else {
					out = tools.Execute(tc.Name, tc.Arguments, cfg.RagIndex)
				}
				if cfg.Preset.Harmony {
					msgs = append(msgs, map[string]any{
						"role":    "user",
						"content": fmt.Sprintf("<tool_result name=\"%s\">\n%s\n</tool_result>", tc.Name, out),
					})
				} else {
					msgs = append(msgs, map[string]any{
						"role":         "tool",
						"tool_call_id": tc.ID,
						"content":      out,
					})
				}
			}
		}
		ch <- streamEvent{kind: "done", messages: msgs, err: fmt.Errorf("stopped after 12 tool steps")}
	}()

	return waitEvent(ch)
}

func (m Model) handleSlash(line string) (Model, tea.Cmd) {
	parts := strings.Fields(line)
	switch parts[0] {
	case "/quit", "/exit", "/q":
		return m, tea.Quit
	case "/help":
		m.append(dimStyle.Render(
			"Model:    /model <key>  /think off|low|med|high  /temp <0..2>  /max-tokens <N>  /show-think\n" +
				"Context:  /rag  /ops  /tools  /add <file>  /cd <dir>  /compact  /clear  /panel\n" +
				"Sessions: /save [name]  /load <name>  /sessions  /export <file.md>  /copy\n" +
				"System:   /guide  /index  /search <q>  /yes  /status  /stop  /quit\n" +
				"Keys:     Ctrl+B panel · Ctrl+R rag · Ctrl+O ops · Ctrl+T think · Ctrl+L clear · ↑/↓ hist"))
	case "/guide":
		m.append(dimStyle.Render(
			"Low-VRAM Quick Guide:\n" +
				"  1. Use Sparse MoE models (e.g. 20B total / 3-4B active) with --n-cpu-moe N\n" +
				"  2. Strip unused mmproj vision projectors (~1 GB VRAM saved on 4 GB GPUs)\n" +
				"  3. Match -t to PHYSICAL cores (hyperthreading hurts MoE matmul!)\n" +
				"  4. Keep -fa on -ctk q8_0 -ctv q8_0; skip dynamic --moe-cache-mib on PCIe Gen3\n" +
				"  5. Use BM25 RAG (0 VRAM, <1 ms) — run `juthi kb add <dir>` to grow your KB\n" +
				"  6. Run `juthi guide` or read docs/LOW_VRAM_GUIDE.md for full benchmarks"))
	case "/panel":
		m.showSide = !m.showSide
		m.relayout()
	case "/temp":
		if len(parts) > 1 {
			v, err := strconv.ParseFloat(parts[1], 64)
			if err != nil || v < 0 || v > 2 {
				m.append(errStyle.Render("usage: /temp <0.0..2.0>"))
				return m, nil
			}
			m.cfg.Temperature = v
		}
		m.append(dimStyle.Render(fmt.Sprintf("temperature: %.2f", m.cfg.Temperature)))
	case "/max-tokens":
		if len(parts) > 1 {
			v, err := strconv.Atoi(parts[1])
			if err != nil || v < 16 || v > 16384 {
				m.append(errStyle.Render("usage: /max-tokens <16..16384>"))
				return m, nil
			}
			m.cfg.MaxTokens = v
		}
		m.append(dimStyle.Render(fmt.Sprintf("max-tokens: %d", m.cfg.MaxTokens)))
	case "/yes":
		m.cfg.AutoYes = !m.cfg.AutoYes
		m.append(dimStyle.Render(fmt.Sprintf("auto-approve bash: %v", m.cfg.AutoYes)))
	case "/clear":
		m.messages = []map[string]any{{"role": "system", "content": BuildSystem(m.cfg)}}
		m.history = nil
		m.lastPrompt = 0
		m.append(dimStyle.Render("context cleared"))
	case "/rag":
		m.toggleRAG()
	case "/ops":
		m.cfg.Ops = !m.cfg.Ops
		m.messages[0] = map[string]any{"role": "system", "content": BuildSystem(m.cfg)}
		m.append(dimStyle.Render(fmt.Sprintf("ops context: %v", m.cfg.Ops)))
	case "/tools":
		m.cfg.UseTools = !m.cfg.UseTools
		m.messages[0] = map[string]any{"role": "system", "content": BuildSystem(m.cfg)}
		m.append(dimStyle.Render(fmt.Sprintf("tools: %v", m.cfg.UseTools)))
	case "/show-think":
		m.cfg.ShowThinking = !m.cfg.ShowThinking
		m.append(dimStyle.Render(fmt.Sprintf("show-think: %v", m.cfg.ShowThinking)))
	case "/think":
		if len(parts) > 1 {
			m.cfg.Think = NormalizeThink(parts[1], m.cfg.Preset)
			m.messages[0] = map[string]any{"role": "system", "content": BuildSystem(m.cfg)}
		}
		m.append(dimStyle.Render("think: " + m.cfg.Think))
	case "/cd":
		if len(parts) < 2 {
			cwd, _ := os.Getwd()
			m.append(dimStyle.Render("cwd: " + cwd))
			return m, nil
		}
		target := expandHome(strings.TrimSpace(strings.TrimPrefix(line, "/cd")))
		if err := os.Chdir(target); err != nil {
			m.append(errStyle.Render("cd failed: " + err.Error()))
			return m, nil
		}
		cwd, _ := os.Getwd()
		m.cwdBase = filepath.Base(cwd)
		m.messages[0] = map[string]any{"role": "system", "content": BuildSystem(m.cfg)}
		m.append(dimStyle.Render("cwd -> " + cwd))
	case "/add":
		if len(parts) < 2 {
			m.append(dimStyle.Render("usage: /add <file-path>"))
			return m, nil
		}
		fpath := expandHome(strings.TrimSpace(strings.TrimPrefix(line, "/add")))
		data, err := os.ReadFile(fpath)
		if err != nil {
			m.append(errStyle.Render("read failed: " + err.Error()))
			return m, nil
		}
		const maxAttach = 12000
		body := string(data)
		note := ""
		if len(body) > maxAttach {
			body = body[:maxAttach]
			note = "\n[truncated to 12 KB]"
		}
		m.messages = append(m.messages, map[string]any{
			"role":    "user",
			"content": fmt.Sprintf("<file path=\"%s\">\n%s%s\n</file>", fpath, body, note),
		})
		m.append(toolStyle.Render(fmt.Sprintf("attached %s (%d bytes)", fpath, len(data))))
	case "/compact":
		if len(m.messages) <= 5 {
			m.append(dimStyle.Render("context already small"))
			return m, nil
		}
		before := len(m.messages)
		keep := m.messages[len(m.messages)-4:]
		m.messages = append([]map[string]any{m.messages[0]}, keep...)
		m.append(dimStyle.Render(fmt.Sprintf("compacted context: %d -> %d messages", before, len(m.messages))))
	case "/save":
		name := "last"
		if len(parts) > 1 {
			name = parts[1]
		}
		p, err := session.Save(name, m.cfg.Preset.ID, m.messages)
		if err != nil {
			m.append(errStyle.Render("save failed: " + err.Error()))
			return m, nil
		}
		m.sessionName = name
		m.append(dimStyle.Render("saved session -> " + p))
	case "/load":
		if len(parts) < 2 {
			m.append(dimStyle.Render("usage: /load <name>"))
			return m, nil
		}
		saved, err := session.Load(parts[1])
		if err != nil {
			m.append(errStyle.Render(err.Error()))
			return m, nil
		}
		m.messages = saved.Messages
		m.sessionName = saved.Name
		m.history = nil
		for _, msg := range saved.Messages {
			role, _ := msg["role"].(string)
			content, _ := msg["content"].(string)
			if role == "user" && content != "" {
				m.append(youCardStyle.Render(youLabelStyle.Render("you") + "\n" + shortPreview(content, 240)))
			} else if role == "assistant" && content != "" {
				m.append(botCardStyle.Render(botLabelStyle.Render("juthi") + "\n" + m.renderMarkdown(content)))
				m.lastReply = content
			}
		}
		m.append(dimStyle.Render(fmt.Sprintf("loaded `%s` (%d msgs)", saved.Name, len(saved.Messages))))
	case "/sessions":
		list, err := session.List()
		if err != nil || len(list) == 0 {
			m.append(dimStyle.Render("no saved sessions yet (use `/save <name>`)"))
			return m, nil
		}
		for _, s := range list {
			m.append(dimStyle.Render(fmt.Sprintf("  %s | %s | %d msgs | %s", s.Name, s.Model, len(s.Messages), s.UpdatedAt)))
		}
	case "/export":
		if len(parts) < 2 {
			m.append(dimStyle.Render("usage: /export <file.md>"))
			return m, nil
		}
		out := expandHome(strings.TrimSpace(strings.TrimPrefix(line, "/export")))
		if err := session.ExportMarkdown(out, m.cfg.Preset.ID, m.messages); err != nil {
			m.append(errStyle.Render("export failed: " + err.Error()))
			return m, nil
		}
		m.append(dimStyle.Render("exported markdown -> " + out))
	case "/copy":
		if m.lastReply == "" {
			m.append(dimStyle.Render("no reply yet to copy"))
			return m, nil
		}
		home, _ := os.UserHomeDir()
		fallback := filepath.Join(home, ".juthi_last.txt")
		_ = os.WriteFile(fallback, []byte(m.lastReply), 0o644)
		copied := false
		for _, bin := range [][]string{{"wl-copy"}, {"xclip", "-selection", "clipboard"}, {"xsel", "--clipboard", "--input"}} {
			if _, err := exec.LookPath(bin[0]); err == nil {
				c := exec.Command(bin[0], bin[1:]...)
				c.Stdin = strings.NewReader(m.lastReply)
				if c.Run() == nil {
					copied = true
					break
				}
			}
		}
		if copied {
			m.append(dimStyle.Render("copied last reply to clipboard"))
		} else {
			m.append(dimStyle.Render("saved last reply -> " + fallback))
		}
	case "/status":
		m.vram = engine.VRAMUsage()
		m.append(dimStyle.Render(fmt.Sprintf("model=%s | vram=%s | temp=%.2f | max=%d | rag_chunks=%d | endpoint=%s/v1",
			m.cfg.Preset.ID, m.vram, m.cfg.Temperature, m.cfg.MaxTokens, chunkCount(m.cfg.RagIndex), m.cfg.Endpoint)))
	case "/stop":
		_ = engine.Stop(m.cfg.App)
		return m, tea.Quit
	case "/index":
		m.busy = true
		m.append(dimStyle.Render("Indexing configured paths..."))
		appCfg := m.cfg.App
		return m, func() tea.Msg {
			t0 := time.Now()
			idx, err := rag.Build(rag.DefaultPaths(appCfg), appCfg.RouterBackupDir)
			return indexDoneMsg{idx: idx, dur: time.Since(t0), err: err}
		}
	case "/search":
		q := strings.TrimSpace(strings.TrimPrefix(line, "/search"))
		if q == "" {
			m.append(dimStyle.Render("usage: /search <query>"))
			return m, nil
		}
		if m.cfg.RagIndex == nil {
			idx, err := rag.Load()
			if err != nil {
				m.append(errStyle.Render(err.Error()))
				return m, nil
			}
			m.cfg.RagIndex = idx
		}
		t0 := time.Now()
		hits := m.cfg.RagIndex.Search(q, 4)
		m.append(dimStyle.Render(fmt.Sprintf("[search] %d hits in %.2f ms", len(hits), float64(time.Since(t0).Microseconds())/1000.0)))
		for _, h := range hits {
			m.append(toolStyle.Render(fmt.Sprintf("  %s (L%d-%d, %.1f)", h.Chunk.Source, h.Chunk.StartLine, h.Chunk.EndLine, h.Score)))
		}
	case "/model":
		if len(parts) < 2 {
			var keys []string
			for _, mc := range m.cfg.App.Models {
				keys = append(keys, mc.Key)
			}
			m.append(dimStyle.Render("usage: /model " + strings.Join(keys, "|")))
			return m, nil
		}
		p, ok := engine.ParsePreset(m.cfg.App, parts[1])
		if !ok {
			m.append(errStyle.Render("unknown model `" + parts[1] + "`"))
			return m, nil
		}
		m.busy = true
		m.append(dimStyle.Render("Switching engine to " + p.ID + "..."))
		appCfg := m.cfg.App
		return m, func() tea.Msg {
			ep, err := engine.Start(appCfg, p, nil)
			return engineReadyMsg{preset: p, endpoint: ep, vram: engine.VRAMUsage(), err: err}
		}
	default:
		m.append(errStyle.Render("unknown command `" + parts[0] + "` (/help for list)"))
	}
	return m, nil
}

func (m *Model) toggleRAG() {
	m.cfg.RAG = !m.cfg.RAG
	if m.cfg.RAG && m.cfg.RagIndex == nil {
		if idx, err := rag.Load(); err == nil {
			m.cfg.RagIndex = idx
		} else {
			m.append(errStyle.Render("RAG index missing — run `/index`"))
		}
	}
	m.append(dimStyle.Render(fmt.Sprintf("rag auto-inject: %v", m.cfg.RAG)))
}

func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		m.relayout()
		return m, nil

	case spinner.TickMsg:
		var cmd tea.Cmd
		m.spin, cmd = m.spin.Update(msg)
		return m, cmd

	case renderTickMsg:
		m.renderPending = false
		if m.busy {
			m.renderViewport()
			m.lastRender = time.Now()
		}
		return m, nil

	case vramMsg:
		m.vram = string(msg)
		return m, nil

	case streamTokenMsg:
		if msg.reasoning {
			m.liveThink += msg.text
			if !m.cfg.ShowThinking {
				return m, waitEvent(m.events)
			}
		} else {
			m.streamBuf += msg.text
		}
		if time.Since(m.lastRender) >= 40*time.Millisecond {
			m.renderViewport()
			m.lastRender = time.Now()
			return m, waitEvent(m.events)
		}
		if !m.renderPending {
			m.renderPending = true
			return m, tea.Batch(waitEvent(m.events), tea.Tick(40*time.Millisecond, func(time.Time) tea.Msg {
				return renderTickMsg{}
			}))
		}
		return m, waitEvent(m.events)

	case turnStatusMsg:
		if m.liveThink != "" && m.cfg.ShowThinking {
			m.append(thinkStyle.Render("think · " + m.liveThink))
		}
		m.liveThink = ""
		if m.streamBuf != "" {
			m.lastReply = m.streamBuf
			m.append(botCardStyle.Render(botLabelStyle.Render("juthi") + "\n" + m.renderMarkdown(m.streamBuf)))
			m.streamBuf = ""
		}
		if strings.Contains(msg.line, "in=") {
			if idx := strings.Index(msg.line, "in="); idx >= 0 {
				rest := msg.line[idx+3:]
				if sp := strings.IndexAny(rest, " ]"); sp > 0 {
					if n, err := strconv.Atoi(rest[:sp]); err == nil {
						m.lastPrompt = n
					}
				}
			}
		}
		if strings.Contains(msg.line, "tok/s") {
			if pipe := strings.Index(msg.line, "| "); pipe >= 0 {
				rest := msg.line[pipe+2:]
				if sp := strings.Index(rest, " tok/s"); sp > 0 {
					if v, err := strconv.ParseFloat(strings.TrimSpace(rest[:sp]), 64); err == nil {
						m.lastTokRate = v
					}
				}
			}
		}
		if strings.HasPrefix(msg.line, "→ ") {
			m.append(toolStyle.Render(msg.line))
		} else {
			m.append(dimStyle.Render(msg.line))
		}
		return m, waitEvent(m.events)

	case confirmReqMsg:
		c := msg
		m.pendingConfirm = &c
		return m, nil

	case turnDoneMsg:
		m.busy = false
		m.pendingConfirm = nil
		if len(msg.messages) > 0 {
			m.messages = msg.messages
		}
		if m.streamBuf != "" {
			m.lastReply = m.streamBuf
			m.append(botCardStyle.Render(botLabelStyle.Render("juthi") + "\n" + m.renderMarkdown(m.streamBuf)))
			m.streamBuf = ""
		}
		m.liveThink = ""
		if msg.err != nil {
			m.append(errStyle.Render("error: " + msg.err.Error()))
		}
		m.renderViewport()
		return m, vramCmd

	case engineReadyMsg:
		m.busy = false
		if msg.err != nil {
			m.append(errStyle.Render("engine error: " + msg.err.Error()))
			return m, nil
		}
		m.cfg.Preset = msg.preset
		m.cfg.Think = msg.preset.DefaultThink
		m.cfg.Endpoint = msg.endpoint
		m.vram = msg.vram
		m.messages = []map[string]any{{"role": "system", "content": BuildSystem(m.cfg)}}
		m.append(dimStyle.Render(fmt.Sprintf("Active: %s (think=%s) | VRAM: %s", msg.preset.ID, m.cfg.Think, msg.vram)))
		return m, nil

	case indexDoneMsg:
		m.busy = false
		if msg.err != nil {
			m.append(errStyle.Render("index error: " + msg.err.Error()))
			return m, nil
		}
		m.cfg.RagIndex = msg.idx
		m.append(dimStyle.Render(fmt.Sprintf("Indexed %d files -> %d chunks in %.2fs", msg.idx.FileCount, len(msg.idx.Chunks), msg.dur.Seconds())))
		return m, nil

	case tea.KeyMsg:
		if m.pendingConfirm != nil {
			switch strings.ToLower(msg.String()) {
			case "y", "enter":
				m.pendingConfirm.reply <- true
				m.pendingConfirm = nil
				return m, waitEvent(m.events)
			case "n", "esc", "ctrl+c":
				m.pendingConfirm.reply <- false
				m.pendingConfirm = nil
				return m, waitEvent(m.events)
			}
			return m, nil
		}

		switch msg.String() {
		case "ctrl+c":
			if m.busy && m.cancelFn != nil {
				m.cancelFn()
				m.append(dimStyle.Render("[cancelled]"))
				return m, nil
			}
			return m, tea.Quit
		case "ctrl+b":
			m.showSide = !m.showSide
			m.relayout()
			return m, nil
		case "ctrl+r":
			m.toggleRAG()
			return m, nil
		case "ctrl+o":
			m.cfg.Ops = !m.cfg.Ops
			m.messages[0] = map[string]any{"role": "system", "content": BuildSystem(m.cfg)}
			m.append(dimStyle.Render(fmt.Sprintf("ops context: %v", m.cfg.Ops)))
			return m, nil
		case "ctrl+t":
			switch m.cfg.Think {
			case "low", "none":
				m.cfg.Think = "medium"
			case "medium":
				m.cfg.Think = "high"
			default:
				m.cfg.Think = m.cfg.Preset.DefaultThink
			}
			m.messages[0] = map[string]any{"role": "system", "content": BuildSystem(m.cfg)}
			m.append(dimStyle.Render("think: " + m.cfg.Think))
			return m, nil
		case "ctrl+l":
			m.messages = []map[string]any{{"role": "system", "content": BuildSystem(m.cfg)}}
			m.history = nil
			m.lastPrompt = 0
			m.append(dimStyle.Render("context cleared"))
			return m, nil
		case "up":
			if !m.busy && len(m.promptHist) > 0 && !strings.Contains(m.input.Value(), "\n") {
				if m.histIdx < 0 {
					m.histIdx = len(m.promptHist) - 1
				} else if m.histIdx > 0 {
					m.histIdx--
				}
				m.input.SetValue(m.promptHist[m.histIdx])
				return m, nil
			}
		case "down":
			if !m.busy && m.histIdx >= 0 && !strings.Contains(m.input.Value(), "\n") {
				if m.histIdx < len(m.promptHist)-1 {
					m.histIdx++
					m.input.SetValue(m.promptHist[m.histIdx])
				} else {
					m.histIdx = -1
					m.input.Reset()
				}
				return m, nil
			}
		case "pgup":
			m.vp.HalfViewUp()
			return m, nil
		case "pgdown":
			m.vp.HalfViewDown()
			return m, nil
		case "enter":
			if m.busy {
				return m, nil
			}
			text := strings.TrimSpace(m.input.Value())
			m.input.Reset()
			if text == "" {
				return m, nil
			}
			if strings.HasPrefix(text, "/") {
				return m.handleSlash(text)
			}
			return m, m.startTurn(text)
		case "alt+enter":
			m.input.InsertString("\n")
			return m, nil
		}
	}

	var cmd tea.Cmd
	m.input, cmd = m.input.Update(msg)
	return m, cmd
}

func (m Model) renderSidebar(h int) string {
	cwdBase := m.cwdBase
	usedMB, totalMB := parseVRAM(m.vram)
	vramBar := progressBar(usedMB, totalMB, 12, colAccent)
	ctxBar := progressBar(m.lastPrompt, m.cfg.App.ContextWindow, 12, colGreen)
	tokText := "—"
	if m.lastTokRate > 0 {
		tokText = fmt.Sprintf("%.1f tok/s", m.lastTokRate)
	}

	var b []string
	b = append(b, sideTitleStyle.Render("ENGINE"))
	b = append(b, sideKeyStyle.Render("Model  ")+sideValStyle.Render(m.cfg.Preset.ID))
	b = append(b, sideKeyStyle.Render("Speed  ")+sideValStyle.Render(tokText))
	b = append(b, sideKeyStyle.Render("Think  ")+sideValStyle.Render(m.cfg.Think))
	b = append(b, sideKeyStyle.Render("Temp   ")+sideValStyle.Render(fmt.Sprintf("%.2f", m.cfg.Temperature)))
	b = append(b, "")
	b = append(b, sideTitleStyle.Render("MEMORY"))
	b = append(b, sideKeyStyle.Render(fmt.Sprintf("VRAM %d/%dM", usedMB, totalMB)))
	b = append(b, vramBar)
	b = append(b, sideKeyStyle.Render(fmt.Sprintf("CTX  %d/%dk", m.lastPrompt, m.cfg.App.ContextWindow/1024)))
	b = append(b, ctxBar)
	b = append(b, "")
	b = append(b, sideTitleStyle.Render("WORKSPACE"))
	b = append(b, sideKeyStyle.Render("Dir    ")+sideValStyle.Render(shortPreview(cwdBase, 14)))
	b = append(b, sideKeyStyle.Render("RAG    ")+sideValStyle.Render(fmt.Sprintf("%d chunks", chunkCount(m.cfg.RagIndex))))
	b = append(b, sideKeyStyle.Render("Sess   ")+sideValStyle.Render(shortPreview(m.sessionName, 14)))
	b = append(b, "")
	b = append(b, sideTitleStyle.Render("HOTKEYS"))
	b = append(b, dimStyle.Render("^B panel   ^R rag"))
	b = append(b, dimStyle.Render("^O ops     ^T think"))
	b = append(b, dimStyle.Render("^L clear   ^C stop"))

	return sidePaneStyle.Width(26).Height(h).Render(strings.Join(b, "\n"))
}

func (m Model) View() string {
	ragPill := pillStyle.Render("RAG")
	if m.cfg.RAG {
		ragPill = pillOnStyle.Render("RAG")
	}
	opsPill := pillStyle.Render("OPS")
	if m.cfg.Ops {
		opsPill = pillOnStyle.Render("OPS")
	}
	toolsPill := pillStyle.Render("TOOLS")
	if m.cfg.UseTools {
		toolsPill = pillOnStyle.Render("TOOLS")
	}

	headerParts := []string{
		badgeStyle.Render("juthi"),
		" ",
		pillStyle.Render(m.cfg.Preset.ID),
		" ",
		pillStyle.Render("think:"+m.cfg.Think),
		" ",
		ragPill,
		" ",
		opsPill,
		" ",
		toolsPill,
	}
	if m.cfg.AutoYes {
		headerParts = append(headerParts, " ", pillWarnStyle.Render("AUTO-Y"))
	}
	if m.busy {
		headerParts = append(headerParts, " ", m.spin.View(), dimStyle.Render("streaming"))
	}
	header := lipgloss.JoinHorizontal(lipgloss.Center, headerParts...)

	var body string
	chatW := max(20, m.vp.Width+2)
	chatPane := chatPaneStyle.Width(chatW).Height(m.vp.Height).Render(m.vp.View())
	if m.showSide && m.width >= 96 {
		body = lipgloss.JoinHorizontal(lipgloss.Top, chatPane, " ", m.renderSidebar(m.vp.Height))
	} else {
		body = chatPane
	}

	var composer string
	if m.pendingConfirm != nil {
		composer = confirmBoxStyle.Width(max(20, m.width-2)).Render(
			fmt.Sprintf("Run bash: `%s` ?   [y] allow    [n] cancel", m.pendingConfirm.command),
		)
	} else {
		composer = inputBoxStyle.Width(max(20, m.width-2)).Render(m.input.View())
	}

	hints := " Enter send · Alt+Enter newline · ^B sidebar · ^R rag · ^O ops · ^T think · ^C cancel/quit · /help "
	if m.width > 0 && len(hints) > m.width {
		hints = hints[:m.width]
	}
	footer := footerStyle.Width(max(20, m.width)).Render(hints)

	return lipgloss.JoinVertical(lipgloss.Left, header, body, composer, footer)
}

func parseVRAM(s string) (int, int) {
	parts := strings.Split(s, ",")
	if len(parts) != 2 {
		return 0, 4096
	}
	p1 := strings.Fields(parts[0])
	p2 := strings.Fields(parts[1])
	used, _ := strconv.Atoi(firstOr(p1, "0"))
	total, _ := strconv.Atoi(firstOr(p2, "4096"))
	if total <= 0 {
		total = 4096
	}
	return used, total
}

func firstOr(a []string, fallback string) string {
	if len(a) > 0 {
		return a[0]
	}
	return fallback
}

func progressBar(val, total, width int, color lipgloss.Color) string {
	if total <= 0 {
		total = 1
	}
	ratio := float64(val) / float64(total)
	if ratio < 0 {
		ratio = 0
	}
	if ratio > 1 {
		ratio = 1
	}
	filled := int(ratio * float64(width))
	if filled > width {
		filled = width
	}
	on := lipgloss.NewStyle().Foreground(color).Render(strings.Repeat("█", filled))
	off := lipgloss.NewStyle().Foreground(lipgloss.Color("#1E293B")).Render(strings.Repeat("░", width-filled))
	pct := int(ratio * 100)
	return fmt.Sprintf("%s%s %3d%%", on, off, pct)
}

func expandHome(p string) string {
	if strings.HasPrefix(p, "~") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, strings.TrimPrefix(p, "~"))
		}
	}
	return p
}

func shortPreview(s string, maxChars int) string {
	flat := strings.ReplaceAll(s, "\n", " ")
	if len(flat) <= maxChars {
		return flat
	}
	return flat[:maxChars] + "..."
}

func chunkCount(idx *rag.Index) int {
	if idx == nil {
		return 0
	}
	return len(idx.Chunks)
}
