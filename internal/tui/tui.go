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
	"juthi/internal/cluster"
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
	RAG            bool
	Pair           bool
	PairThinkerKey string
	PairBuilderKey string
	PairMaxRounds  int
	UseTools       bool
	ShowThinking bool
	AutoYes      bool
	MaxTokens    int
	Temperature  float64
	SystemExtra  string
	ResumeName     string
	Endpoint       string
	Theme          string
	LoadRAGOnStart bool
	RagIndex       *rag.Index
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

type clusterMsg struct {
	snap   cluster.Snapshot
	manual bool
}

type liveTickMsg struct{}

func liveTickCmd() tea.Cmd {
	return tea.Tick(5*time.Second, func(time.Time) tea.Msg { return liveTickMsg{} })
}

func clusterCmd(app config.Config, manual bool) tea.Cmd {
	return func() tea.Msg { return clusterMsg{snap: cluster.Probe(app), manual: manual} }
}

type broadcastDoneMsg struct {
	prompt  string
	replies []cluster.AgentReply
}

type planDoneMsg struct {
	task  string
	model string
	plan  string
	tps   float64
	err   error
}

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

type ragLoadedMsg struct {
	idx *rag.Index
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

type historyEntry struct {
	kind string // "plain", "md"
	text string
}

// All mutable UI fields are value-safe (no strings.Builder on Model!)
type Model struct {
	cfg       Config
	messages  []map[string]any
	history       []historyEntry
	wrapped       []string
	wrappedJoined string
	wrapWidth     int
	md        *glamour.TermRenderer
	mdWidth   int
	mdTheme   string
	styles    themeStyles
	vp        viewport.Model
	input     textarea.Model
	spin      spinner.Model
	width          int
	height         int
	busy           bool
	startingEngine bool
	vram           string
	clusterSnap    cluster.Snapshot
	hasCluster     bool
	showSide       bool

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

func New(cfg Config) Model {
	themeName := cfg.Theme
	if themeName == "" {
		themeName = cfg.App.Theme
	}
	th := resolveTheme(themeName)
	st := buildStyles(th)

	ta := textarea.New()
	ta.Placeholder = "Message juthi... (Enter send · Alt+Enter newline · /help)"
	ta.Focus()
	ta.SetHeight(2)
	ta.ShowLineNumbers = false
	ta.CharLimit = 8000
	ta.Prompt = th.PromptChar
	ta.FocusedStyle.Prompt = lipgloss.NewStyle().Foreground(th.Accent).Bold(true)
	ta.FocusedStyle.Text = lipgloss.NewStyle().Foreground(th.Text)
	ta.FocusedStyle.Placeholder = lipgloss.NewStyle().Foreground(th.Muted)
	ta.FocusedStyle.CursorLine = lipgloss.NewStyle()
	ta.BlurredStyle.Prompt = lipgloss.NewStyle().Foreground(th.Muted)
	ta.BlurredStyle.Text = lipgloss.NewStyle().Foreground(th.Muted)
	ta.BlurredStyle.Placeholder = lipgloss.NewStyle().Foreground(th.Muted)

	vp := viewport.New(76, 18)

	sp := spinner.New()
	sp.Spinner = spinner.Dot
	sp.Style = lipgloss.NewStyle().Foreground(th.Accent)

	msgs := []map[string]any{
		{"role": "system", "content": BuildSystem(cfg)},
	}

	if cfg.PairMaxRounds <= 0 {
		cfg.PairMaxRounds = 2
	}
	if cfg.PairThinkerKey == "" {
		cfg.PairThinkerKey = cfg.App.Cluster.ThinkerModel
	}
	if cfg.PairBuilderKey == "" {
		cfg.PairBuilderKey = cfg.App.Cluster.BuilderModel
	}
	cwd, _ := os.Getwd()
	m := Model{
		cfg:            cfg,
		messages:       msgs,
		styles:         st,
		vp:             vp,
		input:          ta,
		spin:           sp,
		vram:           "…",
		cwdBase:        filepath.Base(cwd),
		showSide:       true,
		startingEngine: cfg.Endpoint == "",
		busy:           cfg.Endpoint == "",
		histIdx:        -1,
		sessionName:    "unsaved",
	}

	if cfg.ResumeName != "" {
		if saved, err := session.Load(cfg.ResumeName); err == nil {
			m.messages = saved.Messages
			m.sessionName = saved.Name
			m.replayMessages(saved.Messages)
			m.appendPlain(m.styles.dim.Render(fmt.Sprintf("Resumed `%s` (%d msgs)", saved.Name, len(saved.Messages))))
		} else {
			m.appendPlain(m.styles.err.Render(err.Error()))
		}
	} else {
		m.appendWelcome()
	}
	return m
}

func (m *Model) applyTheme(name string, persist bool) (string, error) {
	th := resolveTheme(name)
	m.styles = buildStyles(th)
	m.cfg.Theme = th.Name
	m.cfg.App.Theme = th.Name
	m.md = nil
	m.mdTheme = ""
	m.spin.Style = lipgloss.NewStyle().Foreground(th.Accent)
	m.input.Prompt = th.PromptChar
	m.input.FocusedStyle.Prompt = lipgloss.NewStyle().Foreground(th.Accent).Bold(true)
	m.input.FocusedStyle.Text = lipgloss.NewStyle().Foreground(th.Text)
	m.input.FocusedStyle.Placeholder = lipgloss.NewStyle().Foreground(th.Muted)
	m.input.FocusedStyle.CursorLine = lipgloss.NewStyle()
	m.input.BlurredStyle.Prompt = lipgloss.NewStyle().Foreground(th.Muted)
	m.input.BlurredStyle.Text = lipgloss.NewStyle().Foreground(th.Muted)
	m.input.BlurredStyle.Placeholder = lipgloss.NewStyle().Foreground(th.Muted)
	// Re-render history entries using the new theme colors
	m.rebuildHistory()
	if persist {
		if err := config.Save(m.cfg.App); err != nil {
			return th.Name, err
		}
	}
	return th.Name, nil
}

func (m *Model) appendWelcome() {
	lines := []string{
		m.styles.botLabel.Render("juthi") + m.styles.dim.Render(" · dual-laptop AI console"),
		m.styles.sideKey.Render("Model  ") + m.styles.sideVal.Render(m.cfg.Preset.ID) +
			m.styles.dim.Render("   Pair ") + m.styles.sideVal.Render(pairLabel(m.cfg)) +
			m.styles.dim.Render("   KB ") + m.styles.sideVal.Render(fmt.Sprintf("%d chunks", chunkCount(m.cfg.RagIndex))),
		m.styles.dim.Render("Tips: /pair · /swap · /pair <thinker> <builder> · /all · /cluster · ^P pair · /help"),
	}
	m.appendPlain(m.styles.welcomeBox.Render(strings.Join(lines, "\n")))
}

func (m *Model) replayMessages(msgs []map[string]any) {
	for _, msg := range msgs {
		role, _ := msg["role"].(string)
		content, _ := msg["content"].(string)
		if role == "user" && content != "" {
			m.appendPlain("")
			m.appendPlain(m.styles.youCard.Render(m.styles.youLabel.Render("you") + "\n" + shortPreview(content, 240)))
		} else if role == "assistant" && content != "" {
			m.appendPlain("")
			m.appendMarkdown(content)
			m.lastReply = content
		}
	}
}

func (m *Model) rebuildHistory() {
	m.history = nil
	m.wrapped = nil
	if len(m.messages) > 1 {
		m.replayMessages(m.messages)
	} else {
		m.appendWelcome()
	}
	m.rewrap()
	m.renderViewport(true)
}

func (m Model) Init() tea.Cmd {
	cmds := []tea.Cmd{textarea.Blink, m.spin.Tick, vramCmd, clusterCmd(m.cfg.App, false), liveTickCmd()}
	if m.cfg.Endpoint == "" {
		appCfg := m.cfg.App
		preset := m.cfg.Preset
		cmds = append(cmds, func() tea.Msg {
			ep, err := engine.Start(appCfg, preset, nil)
			return engineReadyMsg{preset: preset, endpoint: ep, vram: engine.VRAMUsage(), err: err}
		})
	}
	if m.cfg.LoadRAGOnStart && m.cfg.RagIndex == nil {
		cmds = append(cmds, func() tea.Msg {
			idx, err := rag.Load()
			return ragLoadedMsg{idx: idx, err: err}
		})
	}
	return tea.Batch(cmds...)
}

func wrapPlain(line string, width int) string {
	if width > 4 && line != "" {
		return lipgloss.NewStyle().MaxWidth(width).Width(width).Render(line)
	}
	return line
}

func (m *Model) clearHistory() {
	m.history = nil
	m.wrapped = nil
	m.wrappedJoined = ""
	m.streamBuf = ""
	m.liveThink = ""
	m.lastPrompt = 0
	m.lastTokRate = 0
	m.lastReply = ""
}

func (m *Model) appendPlain(line string) {
	m.history = append(m.history, historyEntry{kind: "plain", text: line})
	if m.wrapWidth != m.vp.Width {
		m.rewrap()
	} else {
		w := wrapPlain(line, m.vp.Width)
		m.wrapped = append(m.wrapped, w)
		if len(m.wrapped) == 1 {
			m.wrappedJoined = w
		} else {
			m.wrappedJoined += "\n" + w
		}
	}
	m.renderViewport(true)
}

func (m *Model) appendMarkdown(content string) {
	m.history = append(m.history, historyEntry{kind: "md", text: content})
	rendered := m.styles.botCard.Render(m.styles.botLabel.Render("juthi") + "\n" + m.renderMarkdown(content))
	if m.wrapWidth != m.vp.Width {
		m.rewrap()
	} else {
		m.wrapped = append(m.wrapped, rendered)
		if len(m.wrapped) == 1 {
			m.wrappedJoined = rendered
		} else {
			m.wrappedJoined += "\n" + rendered
		}
	}
	m.renderViewport(m.vp.AtBottom())
}

// rewrap wraps plain entries once and re-renders markdown at the current width
// without double-wrapping ANSI backgrounds.
func (m *Model) rewrap() {
	m.wrapped = make([]string, len(m.history))
	for i, e := range m.history {
		if e.kind == "md" {
			m.wrapped[i] = m.styles.botCard.Render(m.styles.botLabel.Render("juthi") + "\n" + m.renderMarkdown(e.text))
		} else {
			m.wrapped[i] = wrapPlain(e.text, m.vp.Width)
		}
	}
	m.wrappedJoined = strings.Join(m.wrapped, "\n")
	m.wrapWidth = m.vp.Width
}

func (m *Model) renderViewport(forceBottom bool) {
	wasAtBottom := forceBottom || m.vp.AtBottom()
	if m.wrapWidth != m.vp.Width || len(m.wrapped) != len(m.history) {
		m.rewrap()
	}
	content := m.wrappedJoined
	if m.busy {
		if m.liveThink != "" && m.cfg.ShowThinking {
			tline := wrapPlain(m.styles.think.Render("think · "+m.liveThink), m.vp.Width)
			if content != "" {
				content += "\n"
			}
			content += tline
		}
		if m.streamBuf != "" {
			if content != "" {
				content += "\n\n"
			}
			content += wrapPlain(m.styles.botCard.Render(m.styles.botLabel.Render("juthi")+"\n"+m.streamBuf+"▍"), m.vp.Width)
		}
	}
	m.vp.SetContent(content)
	if wasAtBottom {
		m.vp.GotoBottom()
	}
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
	m.renderViewport(true)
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
	m.appendPlain("")
	m.appendPlain(m.styles.youCard.Render(m.styles.youLabel.Render("you") + "\n" + userText))

	promptText := userText
	if m.cfg.RAG && m.cfg.RagIndex != nil {
		hits := m.cfg.RagIndex.Search(userText, 3)
		if len(hits) > 0 {
			var src []string
			for _, h := range hits {
				src = append(src, fmt.Sprintf("%s:L%d-%d", filepath.Base(h.Chunk.Source), h.Chunk.StartLine, h.Chunk.EndLine))
			}
			m.appendPlain(m.styles.metaLine.Render("  rag · " + strings.Join(src, "  ")))
			ctxText := rag.FormatHits(hits)
			if len(ctxText) > 3600 {
				ctxText = ctxText[:3600]
			}
			promptText = fmt.Sprintf("<kb_context>\n%s\n</kb_context>\n\n%s", ctxText, userText)
		}
	}

	// Keep m.messages clean (no stale <kb_context> bloating future turns);
	// inject RAG chunks only into the outgoing request copy for this turn.
	m.messages = append(m.messages, map[string]any{"role": "user", "content": userText})

	ctx, cancel := context.WithCancel(context.Background())
	m.cancelFn = cancel
	ch := make(chan streamEvent, 128)
	m.events = ch

	cfg := m.cfg
	msgs := make([]map[string]any, len(m.messages))
	copy(msgs, m.messages)
	if promptText != userText {
		msgs[len(msgs)-1] = map[string]any{"role": "user", "content": promptText}
	}

	thinkerP, hasThinker := m.findRolePreset("thinker", cfg.PairThinkerKey)
	builderP, hasBuilder := m.findRolePreset("builder", cfg.PairBuilderKey)
	usePair := cfg.Pair && hasThinker && hasBuilder && thinkerP.Endpoint != "" && builderP.Endpoint != "" && thinkerP.Key != builderP.Key

	go func() {
		defer close(ch)
		if usePair {
			runPairLoop(ctx, ch, cfg, thinkerP, builderP, userText, promptText, msgs)
			return
		}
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
				// Do not persist ephemeral <kb_context> from this turn back into m.messages.
				if promptText != userText && len(m.messages)-1 < len(msgs) {
					msgs[len(m.messages)-1] = map[string]any{"role": "user", "content": userText}
				}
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
		if promptText != userText && len(m.messages)-1 < len(msgs) {
			msgs[len(m.messages)-1] = map[string]any{"role": "user", "content": userText}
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
		m.appendPlain(m.styles.dim.Render(
			"Pair:     /pair [thinker builder]  /swap (flip Thinker⇄Builder)  ^P toggle pair\n" +
				"Cluster:  /thinker  /builder  /moe  /plan <task>  /all <prompt>  /ask <agent> <prompt>  /cluster\n" +
				"Model:    /model <key>  /think off|low|med|high  /temp <0..2>  /max-tokens <N>  /show-think\n" +
				"Context:  /rag  /ops  /tools  /add <file>  /cd <dir>  /compact  /clear  /panel\n" +
				"Theme:    /theme " + strings.Join(ThemeNames(), "|") + "\n" +
				"Sessions: /save [name]  /load <name>  /sessions  /export <file.md>  /copy\n" +
				"System:   /guide  /index  /search <q>  /yes  /status  /stop  /quit\n" +
				"Keys:     ^P pair · ^B panel · ^R rag · ^O ops · ^T think · ^L clear · ↑/↓ hist · wheel/PgUp/PgDn"))
	case "/pair":
		if len(parts) >= 3 {
			tp, ok1 := engine.ParsePreset(m.cfg.App, parts[1])
			bp, ok2 := engine.ParsePreset(m.cfg.App, parts[2])
			if !ok1 || !ok2 {
				m.appendPlain(m.styles.err.Render("usage: /pair <thinker_key> <builder_key>"))
				return m, nil
			}
			m.cfg.PairThinkerKey = tp.Key
			m.cfg.PairBuilderKey = bp.Key
			m.cfg.Pair = true
			m.appendPlain(m.styles.dim.Render(fmt.Sprintf("pair ON: Thinker=%s (%s) ⇄ Builder=%s (%s)", tp.Key, tp.ID, bp.Key, bp.ID)))
			return m, nil
		}
		m.cfg.Pair = !m.cfg.Pair
		m.appendPlain(m.styles.dim.Render(fmt.Sprintf("pair mode: %v (%s)", m.cfg.Pair, pairLabel(m.cfg))))
	case "/swap":
		m.cfg.PairThinkerKey, m.cfg.PairBuilderKey = m.cfg.PairBuilderKey, m.cfg.PairThinkerKey
		m.cfg.Pair = true
		m.appendPlain(m.styles.dim.Render(fmt.Sprintf("swapped! Thinker=%s ⇄ Builder=%s", m.cfg.PairThinkerKey, m.cfg.PairBuilderKey)))
	case "/thinker":
		return m.switchByRole("thinker", m.cfg.App.Cluster.ThinkerModel)
	case "/builder":
		return m.switchByRole("builder", m.cfg.App.Cluster.BuilderModel)
	case "/moe":
		return m.switchByRole("moe", m.cfg.App.Cluster.MoEModel)
	case "/cluster":
		m.appendPlain(m.styles.dim.Render("Probing two-laptop cluster..."))
		return m, clusterCmd(m.cfg.App, true)
	case "/plan":
		task := strings.TrimSpace(strings.TrimPrefix(line, "/plan"))
		if task == "" {
			m.appendPlain(m.styles.err.Render("usage: /plan <task>"))
			return m, nil
		}
		p, ok := m.findRolePreset("thinker", m.cfg.App.Cluster.ThinkerModel)
		if !ok {
			p = m.cfg.Preset
		}
		ep := p.Endpoint
		if ep == "" {
			ep = m.cfg.Endpoint
		}
		m.busy = true
		m.appendPlain(m.styles.dim.Render(fmt.Sprintf("Planning with Thinker `%s` (%s)...", p.Key, p.ID)))
		return m, func() tea.Msg {
			msgs := []map[string]any{
				{"role": "system", "content": "You are the Architect/Thinker. Produce a concise numbered implementation plan (max 7 bullets) with exact files/commands. No fluff."},
				{"role": "user", "content": task},
			}
			res, err := client.StreamChat(context.Background(), ep, p.ID, p.Harmony, msgs, nil, false, "none", 600, 0.2, client.Callbacks{})
			return planDoneMsg{task: task, model: p.ID, plan: res.Content, tps: res.TokPerSec, err: err}
		}
	case "/all", "/broadcast":
		prompt := strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(line, "/broadcast"), "/all"))
		if prompt == "" {
			m.appendPlain(m.styles.err.Render("usage: /all <prompt>"))
			return m, nil
		}
		m.busy = true
		appCfg := m.cfg.App
		m.appendPlain(m.styles.dim.Render("Broadcasting (plan mode) to desktop:agy, juthi:agy, juthi:qwen, juthi:opencode..."))
		return m, func() tea.Msg {
			replies := cluster.Broadcast(context.Background(), appCfg, cluster.DefaultTargets(), prompt, "plan")
			return broadcastDoneMsg{prompt: prompt, replies: replies}
		}
	case "/ask":
		if len(parts) < 3 {
			m.appendPlain(m.styles.err.Render("usage: /ask <desktop:agy|juthi:agy|juthi:qwen|juthi:opencode> <prompt>"))
			return m, nil
		}
		target := parts[1]
		prompt := strings.TrimSpace(strings.Join(parts[2:], " "))
		m.busy = true
		appCfg := m.cfg.App
		m.appendPlain(m.styles.dim.Render("Asking " + target + " (plan mode)..."))
		return m, func() tea.Msg {
			rep := cluster.AskOne(context.Background(), appCfg, target, prompt, "plan")
			return broadcastDoneMsg{prompt: prompt, replies: []cluster.AgentReply{rep}}
		}
	case "/theme":
		if len(parts) < 2 {
			m.appendPlain(m.styles.dim.Render("active theme: " + m.styles.theme.Name + "  (available: " + strings.Join(ThemeNames(), ", ") + ")"))
			return m, nil
		}
		target := strings.ToLower(strings.TrimSpace(parts[1]))
		if _, ok := themes[target]; !ok {
			m.appendPlain(m.styles.err.Render("unknown theme `" + parts[1] + "` (choose: " + strings.Join(ThemeNames(), ", ") + ")"))
			return m, nil
		}
		name, err := m.applyTheme(target, true)
		if err != nil {
			m.appendPlain(m.styles.err.Render("theme applied, but save failed: " + err.Error()))
		} else {
			m.appendPlain(m.styles.dim.Render("theme -> " + name + " (saved to " + config.Path() + ")"))
		}
	case "/guide":
		m.appendPlain(m.styles.dim.Render(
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
				m.appendPlain(m.styles.err.Render("usage: /temp <0.0..2.0>"))
				return m, nil
			}
			m.cfg.Temperature = v
		}
		m.appendPlain(m.styles.dim.Render(fmt.Sprintf("temperature: %.2f", m.cfg.Temperature)))
	case "/max-tokens":
		if len(parts) > 1 {
			v, err := strconv.Atoi(parts[1])
			if err != nil || v < 16 || v > 16384 {
				m.appendPlain(m.styles.err.Render("usage: /max-tokens <16..16384>"))
				return m, nil
			}
			m.cfg.MaxTokens = v
		}
		m.appendPlain(m.styles.dim.Render(fmt.Sprintf("max-tokens: %d", m.cfg.MaxTokens)))
	case "/yes":
		m.cfg.AutoYes = !m.cfg.AutoYes
		m.appendPlain(m.styles.dim.Render(fmt.Sprintf("auto-approve bash: %v", m.cfg.AutoYes)))
	case "/clear":
		m.messages = []map[string]any{{"role": "system", "content": BuildSystem(m.cfg)}}
		m.clearHistory()
		m.appendWelcome()
	case "/rag":
		m.toggleRAG()
	case "/ops":
		m.cfg.Ops = !m.cfg.Ops
		m.messages[0] = map[string]any{"role": "system", "content": BuildSystem(m.cfg)}
		m.appendPlain(m.styles.dim.Render(fmt.Sprintf("ops context: %v", m.cfg.Ops)))
	case "/tools":
		m.cfg.UseTools = !m.cfg.UseTools
		m.messages[0] = map[string]any{"role": "system", "content": BuildSystem(m.cfg)}
		m.appendPlain(m.styles.dim.Render(fmt.Sprintf("tools: %v", m.cfg.UseTools)))
	case "/show-think":
		m.cfg.ShowThinking = !m.cfg.ShowThinking
		m.appendPlain(m.styles.dim.Render(fmt.Sprintf("show-think: %v", m.cfg.ShowThinking)))
	case "/think":
		if len(parts) > 1 {
			m.cfg.Think = NormalizeThink(parts[1], m.cfg.Preset)
			m.messages[0] = map[string]any{"role": "system", "content": BuildSystem(m.cfg)}
		}
		m.appendPlain(m.styles.dim.Render("think: " + m.cfg.Think))
	case "/cd":
		if len(parts) < 2 {
			cwd, _ := os.Getwd()
			m.appendPlain(m.styles.dim.Render("cwd: " + cwd))
			return m, nil
		}
		target := expandHome(strings.TrimSpace(strings.TrimPrefix(line, "/cd")))
		if err := os.Chdir(target); err != nil {
			m.appendPlain(m.styles.err.Render("cd failed: " + err.Error()))
			return m, nil
		}
		cwd, _ := os.Getwd()
		m.cwdBase = filepath.Base(cwd)
		m.messages[0] = map[string]any{"role": "system", "content": BuildSystem(m.cfg)}
		m.appendPlain(m.styles.dim.Render("cwd -> " + cwd))
	case "/add":
		if len(parts) < 2 {
			m.appendPlain(m.styles.dim.Render("usage: /add <file-path>"))
			return m, nil
		}
		fpath := expandHome(strings.TrimSpace(strings.TrimPrefix(line, "/add")))
		data, err := os.ReadFile(fpath)
		if err != nil {
			m.appendPlain(m.styles.err.Render("read failed: " + err.Error()))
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
		m.appendPlain(m.styles.tool.Render(fmt.Sprintf("attached %s (%d bytes)", fpath, len(data))))
	case "/compact":
		if len(m.messages) <= 5 {
			m.appendPlain(m.styles.dim.Render("context already small"))
			return m, nil
		}
		before := len(m.messages)
		keep := m.messages[len(m.messages)-4:]
		m.messages = append([]map[string]any{m.messages[0]}, keep...)
		m.appendPlain(m.styles.dim.Render(fmt.Sprintf("compacted context: %d -> %d messages", before, len(m.messages))))
	case "/save":
		name := "last"
		if len(parts) > 1 {
			name = parts[1]
		}
		p, err := session.Save(name, m.cfg.Preset.ID, m.messages)
		if err != nil {
			m.appendPlain(m.styles.err.Render("save failed: " + err.Error()))
			return m, nil
		}
		m.sessionName = name
		m.appendPlain(m.styles.dim.Render("saved session -> " + p))
	case "/load":
		if len(parts) < 2 {
			m.appendPlain(m.styles.dim.Render("usage: /load <name>"))
			return m, nil
		}
		saved, err := session.Load(parts[1])
		if err != nil {
			m.appendPlain(m.styles.err.Render(err.Error()))
			return m, nil
		}
		m.messages = saved.Messages
		m.sessionName = saved.Name
		m.clearHistory()
		m.replayMessages(saved.Messages)
		m.appendPlain(m.styles.dim.Render(fmt.Sprintf("loaded `%s` (%d msgs)", saved.Name, len(saved.Messages))))
	case "/sessions":
		list, err := session.List()
		if err != nil || len(list) == 0 {
			m.appendPlain(m.styles.dim.Render("no saved sessions yet (use `/save <name>`)"))
			return m, nil
		}
		for _, s := range list {
			m.appendPlain(m.styles.dim.Render(fmt.Sprintf("  %s | %s | %d msgs | %s", s.Name, s.Model, len(s.Messages), s.UpdatedAt)))
		}
	case "/export":
		if len(parts) < 2 {
			m.appendPlain(m.styles.dim.Render("usage: /export <file.md>"))
			return m, nil
		}
		out := expandHome(strings.TrimSpace(strings.TrimPrefix(line, "/export")))
		if err := session.ExportMarkdown(out, m.cfg.Preset.ID, m.messages); err != nil {
			m.appendPlain(m.styles.err.Render("export failed: " + err.Error()))
			return m, nil
		}
		m.appendPlain(m.styles.dim.Render("exported markdown -> " + out))
	case "/copy":
		if m.lastReply == "" {
			m.appendPlain(m.styles.dim.Render("no reply yet to copy"))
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
			m.appendPlain(m.styles.dim.Render("copied last reply to clipboard"))
		} else {
			m.appendPlain(m.styles.dim.Render("saved last reply -> " + fallback))
		}
	case "/status":
		m.vram = engine.VRAMUsage()
		m.appendPlain(m.styles.dim.Render(fmt.Sprintf("model=%s | theme=%s | vram=%s | temp=%.2f | max=%d | rag_chunks=%d | endpoint=%s/v1",
			m.cfg.Preset.ID, m.styles.theme.Name, m.vram, m.cfg.Temperature, m.cfg.MaxTokens, chunkCount(m.cfg.RagIndex), m.cfg.Endpoint)))
	case "/stop":
		_ = engine.Stop(m.cfg.App)
		return m, tea.Quit
	case "/index":
		m.busy = true
		m.appendPlain(m.styles.dim.Render("Indexing configured paths..."))
		appCfg := m.cfg.App
		return m, func() tea.Msg {
			t0 := time.Now()
			idx, err := rag.Build(rag.DefaultPaths(appCfg), appCfg.RouterBackupDir)
			return indexDoneMsg{idx: idx, dur: time.Since(t0), err: err}
		}
	case "/search":
		q := strings.TrimSpace(strings.TrimPrefix(line, "/search"))
		if q == "" {
			m.appendPlain(m.styles.dim.Render("usage: /search <query>"))
			return m, nil
		}
		if m.cfg.RagIndex == nil {
			idx, err := rag.Load()
			if err != nil {
				m.appendPlain(m.styles.err.Render(err.Error()))
				return m, nil
			}
			m.cfg.RagIndex = idx
		}
		t0 := time.Now()
		hits := m.cfg.RagIndex.Search(q, 4)
		m.appendPlain(m.styles.dim.Render(fmt.Sprintf("[search] %d hits in %.2f ms", len(hits), float64(time.Since(t0).Microseconds())/1000.0)))
		for _, h := range hits {
			m.appendPlain(m.styles.tool.Render(fmt.Sprintf("  %s (L%d-%d, %.1f)", h.Chunk.Source, h.Chunk.StartLine, h.Chunk.EndLine, h.Score)))
		}
	case "/model":
		if len(parts) < 2 {
			var keys []string
			for _, mc := range m.cfg.App.Models {
				keys = append(keys, mc.Key)
			}
			m.appendPlain(m.styles.dim.Render("usage: /model " + strings.Join(keys, "|")))
			return m, nil
		}
		p, ok := engine.ParsePreset(m.cfg.App, parts[1])
		if !ok {
			m.appendPlain(m.styles.err.Render("unknown model `" + parts[1] + "`"))
			return m, nil
		}
		m.busy = true
		m.appendPlain(m.styles.dim.Render("Switching engine to " + p.ID + "..."))
		appCfg := m.cfg.App
		return m, func() tea.Msg {
			ep, err := engine.Start(appCfg, p, nil)
			return engineReadyMsg{preset: p, endpoint: ep, vram: engine.VRAMUsage(), err: err}
		}
	default:
		m.appendPlain(m.styles.err.Render("unknown command `" + parts[0] + "` (/help for list)"))
	}
	return m, nil
}

func (m *Model) toggleRAG() {
	m.cfg.RAG = !m.cfg.RAG
	if m.cfg.RAG && m.cfg.RagIndex == nil {
		if idx, err := rag.Load(); err == nil {
			m.cfg.RagIndex = idx
		} else {
			m.appendPlain(m.styles.err.Render("RAG index missing — run `/index`"))
		}
	}
	m.appendPlain(m.styles.dim.Render(fmt.Sprintf("rag auto-inject: %v", m.cfg.RAG)))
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
			m.renderViewport(false)
			m.lastRender = time.Now()
		}
		return m, nil

	case vramMsg:
		m.vram = string(msg)
		return m, nil

	case liveTickMsg:
		return m, tea.Batch(vramCmd, clusterCmd(m.cfg.App, false), liveTickCmd())

	case clusterMsg:
		s := msg.snap
		m.clusterSnap = s
		m.hasCluster = true
		peerO := "off"
		if s.PeerOllamaUp {
			peerO = fmt.Sprintf("up (%dms)", s.PeerOllamaMs)
		}
		if msg.manual && !m.startingEngine {
			m.appendPlain(m.styles.dim.Render(fmt.Sprintf("cluster · %s ollama=%v (act:%s) br=%v | %s ollama=%s (act:%s) br=%v",
				s.LocalNode, s.LocalOllamaUp, shortPreview(s.LocalActiveModel, 18), s.LocalBridgeUp,
				s.PeerNode, peerO, shortPreview(s.PeerActiveModel, 18), s.PeerBridgeUp)))
		}
		return m, nil

	case planDoneMsg:
		m.busy = false
		if msg.err != nil {
			m.appendPlain(m.styles.err.Render("plan error: " + msg.err.Error()))
			return m, nil
		}
		m.appendPlain("")
		m.appendPlain(m.styles.metaLine.Render(fmt.Sprintf("  thinker plan · %s (%.1f tok/s)", msg.model, msg.tps)))
		m.appendMarkdown(msg.plan)
		m.lastReply = msg.plan
		m.messages = append(m.messages,
			map[string]any{"role": "user", "content": msg.task},
			map[string]any{"role": "assistant", "content": msg.plan},
		)
		return m, nil

	case broadcastDoneMsg:
		m.busy = false
		m.appendPlain("")
		m.appendPlain(m.styles.metaLine.Render("  broadcast · " + shortPreview(msg.prompt, 70)))
		var sb strings.Builder
		for _, r := range msg.replies {
			st := "OK"
			if !r.OK {
				st = "ERR"
			}
			fmt.Fprintf(&sb, "### %s (%s · %.1fs)\n%s\n\n", r.Target, st, r.Elapsed.Seconds(), r.Text)
		}
		md := strings.TrimSpace(sb.String())
		m.appendMarkdown(md)
		m.lastReply = md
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
			m.renderViewport(false)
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
			m.appendPlain(m.styles.think.Render("think · " + m.liveThink))
		}
		m.liveThink = ""
		if m.streamBuf != "" {
			m.lastReply = m.streamBuf
			m.appendPlain("")
			m.appendMarkdown(m.streamBuf)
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
			m.appendPlain(m.styles.tool.Render("  " + msg.line))
		} else {
			m.appendPlain(m.styles.metaLine.Render("  " + msg.line))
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
			m.appendPlain("")
			m.appendMarkdown(m.streamBuf)
			m.streamBuf = ""
		}
		m.liveThink = ""
		if msg.err != nil {
			m.appendPlain(m.styles.err.Render("error: " + msg.err.Error()))
		}
		if m.autoCompact() {
			m.appendPlain(m.styles.dim.Render("  [auto-compact] trimmed older tool outputs to preserve context headroom"))
		}
		m.renderViewport(false)
		return m, tea.Batch(vramCmd, clusterCmd(m.cfg.App, false))

	case engineReadyMsg:
		wasStarting := m.startingEngine
		m.startingEngine = false
		m.busy = false
		if msg.err != nil {
			m.appendPlain(m.styles.err.Render("engine error: " + msg.err.Error()))
			return m, nil
		}
		m.cfg.Preset = msg.preset
		if !wasStarting || m.cfg.Think == "" {
			m.cfg.Think = msg.preset.DefaultThink
		}
		m.cfg.Endpoint = msg.endpoint
		m.vram = msg.vram
		m.messages[0] = map[string]any{"role": "system", "content": BuildSystem(m.cfg)}
		if !wasStarting {
			m.appendPlain(m.styles.dim.Render(fmt.Sprintf("Active: %s (think=%s) | VRAM: %s", msg.preset.ID, m.cfg.Think, msg.vram)))
		}
		return m, nil

	case ragLoadedMsg:
		if msg.err != nil {
			m.appendPlain(m.styles.dim.Render("rag · index missing (run /index)"))
			return m, nil
		}
		m.cfg.RagIndex = msg.idx
		return m, nil

	case indexDoneMsg:
		m.busy = false
		if msg.err != nil {
			m.appendPlain(m.styles.err.Render("index error: " + msg.err.Error()))
			return m, nil
		}
		m.cfg.RagIndex = msg.idx
		m.appendPlain(m.styles.dim.Render(fmt.Sprintf("Indexed %d files -> %d chunks in %.2fs", msg.idx.FileCount, len(msg.idx.Chunks), msg.dur.Seconds())))
		return m, nil

	case tea.MouseMsg:
		var cmd tea.Cmd
		m.vp, cmd = m.vp.Update(msg)
		return m, cmd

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
				m.appendPlain(m.styles.dim.Render("[cancelled]"))
				return m, nil
			}
			return m, tea.Quit
		case "ctrl+p":
			m.cfg.Pair = !m.cfg.Pair
			m.appendPlain(m.styles.dim.Render(fmt.Sprintf("pair mode: %v (%s)", m.cfg.Pair, pairLabel(m.cfg))))
			return m, nil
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
			m.appendPlain(m.styles.dim.Render(fmt.Sprintf("ops context: %v", m.cfg.Ops)))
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
			m.appendPlain(m.styles.dim.Render("think: " + m.cfg.Think))
			return m, nil
		case "ctrl+l":
			m.messages = []map[string]any{{"role": "system", "content": BuildSystem(m.cfg)}}
			m.clearHistory()
			m.appendWelcome()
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
	st := m.styles
	th := st.theme
	cwdBase := m.cwdBase
	usedMB, totalMB := parseVRAM(m.vram)
	vramCol := barColor(usedMB, totalMB, th.Accent, th.Amber, th.Red)
	ctxCol := barColor(m.lastPrompt, m.cfg.App.ContextWindow, th.Green, th.Amber, th.Red)
	vramBar := progressBar(usedMB, totalMB, 16, vramCol, st.barTrack, st.barText)
	ctxBar := progressBar(m.lastPrompt, m.cfg.App.ContextWindow, 16, ctxCol, st.barTrack, st.barText)
	tokText := "—"
	if m.lastTokRate > 0 {
		tokText = fmt.Sprintf("%.1f tok/s", m.lastTokRate)
	}
	rule := st.sideRule.Render(strings.Repeat("─", 22))
	kv := func(k, v string) string {
		return st.sideKey.Render(fmt.Sprintf("%-6s ", k)) + st.sideVal.Render(v)
	}

	var b []string
	b = append(b, st.sideTitle.Render("ENGINE"))
	b = append(b, rule)
	b = append(b, kv("Model", shortPreview(m.cfg.Preset.ID, 15)))
	b = append(b, kv("Speed", tokText))
	b = append(b, kv("Think", m.cfg.Think))
	b = append(b, kv("Temp", fmt.Sprintf("%.2f", m.cfg.Temperature)))
	b = append(b, "")
	b = append(b, st.sideTitle.Render("MEMORY"))
	b = append(b, rule)
	b = append(b, st.sideKey.Render(fmt.Sprintf("VRAM %d/%dM", usedMB, totalMB)))
	b = append(b, vramBar)
	b = append(b, st.sideKey.Render(fmt.Sprintf("CTX  %d/%dk", m.lastPrompt, m.cfg.App.ContextWindow/1024)))
	b = append(b, ctxBar)
	b = append(b, "")
	b = append(b, st.sideTitle.Render("WORKSPACE"))
	b = append(b, rule)
	b = append(b, kv("Dir", shortPreview(cwdBase, 15)))
	b = append(b, kv("RAG", fmt.Sprintf("%d chunks", chunkCount(m.cfg.RagIndex))))
	b = append(b, kv("Sess", shortPreview(m.sessionName, 15)))
	b = append(b, kv("Theme", th.Name))
	b = append(b, "")
	b = append(b, st.sideTitle.Render("PAIR"))
	b = append(b, rule)
	if m.cfg.Pair {
		b = append(b, kv("Think", shortPreview(m.cfg.PairThinkerKey, 15)))
		b = append(b, kv("Build", shortPreview(m.cfg.PairBuilderKey, 15)))
	} else {
		b = append(b, st.dim.Render("off (^P or /pair)"))
	}
	if m.hasCluster {
		s := m.clusterSnap
		dot := func(ok bool) string {
			if ok {
				return lipgloss.NewStyle().Foreground(th.Green).Render("●")
			}
			return lipgloss.NewStyle().Foreground(th.Red).Render("○")
		}
		peerMs := "off"
		if s.PeerOllamaUp {
			peerMs = fmt.Sprintf("%dms", s.PeerOllamaMs)
		}
		b = append(b, "")
		b = append(b, st.sideTitle.Render("CLUSTER (5s)"))
		b = append(b, rule)
		b = append(b, fmt.Sprintf("%s %s  %s br", dot(s.LocalOllamaUp), shortPreview(s.LocalNode, 7), dot(s.LocalBridgeUp)))
		if s.LocalActiveModel != "" {
			b = append(b, st.dim.Render("  "+shortPreview(s.LocalActiveModel, 20)))
		}
		b = append(b, fmt.Sprintf("%s %s %s %s br", dot(s.PeerOllamaUp), shortPreview(s.PeerNode, 7), peerMs, dot(s.PeerBridgeUp)))
		if s.PeerActiveModel != "" {
			b = append(b, st.dim.Render("  "+shortPreview(s.PeerActiveModel, 20)))
		}
	}
	b = append(b, "")
	b = append(b, st.sideTitle.Render("KEYS"))
	b = append(b, rule)
	b = append(b, st.dim.Render("^B side    ^R rag"))
	b = append(b, st.dim.Render("^O ops     ^T think"))
	b = append(b, st.dim.Render("^L clear   ^C stop"))

	return st.sidePane.Width(26).Height(h).Render(strings.Join(b, "\n"))
}

func (m Model) View() string {
	st := m.styles
	ragPill := st.pill.Render("RAG")
	if m.cfg.RAG {
		ragPill = st.pillOn.Render("RAG")
	}
	pairPill := st.pill.Render("PAIR")
	if m.cfg.Pair {
		pairPill = st.pillOn.Render("PAIR")
	}
	opsPill := st.pill.Render("OPS")
	if m.cfg.Ops {
		opsPill = st.pillOn.Render("OPS")
	}
	toolsPill := st.pill.Render("TOOLS")
	if m.cfg.UseTools {
		toolsPill = st.pillOn.Render("TOOLS")
	}

	modelBadge := shortPreview(m.cfg.Preset.ID, 18)
	if m.cfg.Pair {
		modelBadge = shortPreview(m.cfg.PairThinkerKey, 10) + "⇄" + shortPreview(m.cfg.PairBuilderKey, 10)
	} else if m.cfg.Preset.Role != "" {
		modelBadge = strings.ToUpper(m.cfg.Preset.Role) + ":" + shortPreview(m.cfg.Preset.Key, 12)
	}
	leftParts := []string{
		st.badge.Render("juthi"),
		" ",
		st.pillSec.Render(modelBadge),
		" ",
		pairPill,
		" ",
		st.pill.Render("think:" + m.cfg.Think),
		" ",
		ragPill,
		" ",
		opsPill,
		" ",
		toolsPill,
	}
	if m.cfg.AutoYes {
		leftParts = append(leftParts, " ", st.pillWarn.Render("AUTO-Y"))
	}
	left := lipgloss.JoinHorizontal(lipgloss.Center, leftParts...)

	var right string
	if m.startingEngine {
		right = st.headerBar.Render(m.spin.View() + " starting engine")
	} else if m.busy {
		right = st.headerBar.Render(m.spin.View() + " streaming")
	} else if !m.vp.AtBottom() {
		right = st.scrollBadge.Render(fmt.Sprintf("scroll %d%%", int(m.vp.ScrollPercent()*100)))
	} else {
		right = st.pill.Render("● " + st.theme.Name)
	}
	gap := 0
	if m.width > 0 {
		gap = m.width - lipgloss.Width(left) - lipgloss.Width(right)
		if gap < 1 {
			gap = 1
		}
	}
	headerLine := left + st.headerBar.Render(strings.Repeat(" ", gap)) + right
	header := st.headerBar.Width(max(20, m.width)).Render(headerLine)

	var body string
	chatW := max(20, m.vp.Width+2)
	chatPane := st.chatPane.Width(chatW).Height(m.vp.Height).Render(m.vp.View())
	if m.showSide && m.width >= 96 {
		body = lipgloss.JoinHorizontal(lipgloss.Top, chatPane, " ", m.renderSidebar(m.vp.Height))
	} else {
		body = chatPane
	}

	var composer string
	if m.pendingConfirm != nil {
		composer = st.confirmBox.Width(max(20, m.width-2)).Render(
			fmt.Sprintf("Run bash: `%s` ?   [y] allow    [n] cancel", m.pendingConfirm.command),
		)
	} else if m.busy {
		composer = st.inputBusy.Width(max(20, m.width-2)).Render(m.input.View())
	} else {
		composer = st.inputBox.Width(max(20, m.width-2)).Render(m.input.View())
	}

	hints := "Enter send · ^P pair · /swap · /all · /cluster · ^B side · ^R rag · /help"
	if m.busy {
		hints = "Ctrl+C cancel stream · PgUp/PgDn or wheel to scroll"
	}
	if m.width > 4 {
		hints = truncateRunes(hints, m.width-2)
	}
	footer := st.footer.Width(max(20, m.width)).Render(hints)

	return lipgloss.JoinVertical(lipgloss.Left, header, body, composer, footer)
}

func barColor(val, total int, ok, warn, high lipgloss.Color) lipgloss.Color {
	if total <= 0 {
		return ok
	}
	pct := float64(val) / float64(total)
	if pct >= 0.90 {
		return high
	}
	if pct >= 0.75 {
		return warn
	}
	return ok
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

func progressBar(val, total, width int, color lipgloss.Color, trackStyle, textStyle lipgloss.Style) string {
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
	on := lipgloss.NewStyle().Foreground(color).Render(strings.Repeat("━", filled))
	off := trackStyle.Render(strings.Repeat("─", width-filled))
	pct := textStyle.Render(fmt.Sprintf(" %3d%%", int(ratio*100)))
	return on + off + pct
}

func expandHome(p string) string {
	if strings.HasPrefix(p, "~") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, strings.TrimPrefix(p, "~"))
		}
	}
	return p
}

func truncateRunes(s string, maxChars int) string {
	if maxChars <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= maxChars {
		return s
	}
	if maxChars <= 1 {
		return "…"
	}
	return string(r[:maxChars-1]) + "…"
}

func shortPreview(s string, maxChars int) string {
	flat := strings.ReplaceAll(s, "\n", " ")
	return truncateRunes(flat, maxChars)
}

func (m *Model) findRolePreset(role, preferredKey string) (engine.Preset, bool) {
	if preferredKey != "" {
		if p, ok := engine.ParsePreset(m.cfg.App, preferredKey); ok {
			return p, true
		}
	}
	for _, mc := range m.cfg.App.Models {
		if strings.EqualFold(mc.Role, role) {
			return engine.FromConfig(mc), true
		}
	}
	return engine.Preset{}, false
}

func (m Model) switchByRole(role, preferredKey string) (Model, tea.Cmd) {
	p, ok := m.findRolePreset(role, preferredKey)
	if !ok {
		m.appendPlain(m.styles.err.Render("no `" + role + "` model configured in " + config.Path()))
		return m, nil
	}
	m.busy = true
	m.appendPlain(m.styles.dim.Render(fmt.Sprintf("Switching to %s -> %s (%s)...", strings.ToUpper(role), p.Key, p.ID)))
	appCfg := m.cfg.App
	return m, func() tea.Msg {
		ep, err := engine.Start(appCfg, p, nil)
		return engineReadyMsg{preset: p, endpoint: ep, vram: engine.VRAMUsage(), err: err}
	}
}

// autoCompact trims bulky older tool results once prompt usage crosses 75% of CTX (goose pattern).
func (m *Model) autoCompact() bool {
	if m.cfg.App.ContextWindow <= 0 || m.lastPrompt < (m.cfg.App.ContextWindow*75)/100 {
		return false
	}
	changed := false
	cutoff := len(m.messages) - 4
	for i := 1; i < cutoff; i++ {
		role, _ := m.messages[i]["role"].(string)
		content, _ := m.messages[i]["content"].(string)
		if (role == "tool" || strings.HasPrefix(content, "<tool_result")) && len(content) > 400 {
			m.messages[i]["content"] = content[:240] + "\n...[auto-compacted]"
			changed = true
		}
	}
	return changed
}

func pairLabel(cfg Config) string {
	if !cfg.Pair {
		return "off"
	}
	return fmt.Sprintf("%s⇄%s", cfg.PairThinkerKey, cfg.PairBuilderKey)
}

// ParseReviewVerdict returns ("fix", instruction) when Thinker requests a follow-up build step,
// otherwise ("done", summary).
func ParseReviewVerdict(reply string) (string, string) {
	trimmed := strings.TrimSpace(reply)
	upper := strings.ToUpper(trimmed)
	if strings.HasPrefix(upper, "FIX:") {
		return "fix", strings.TrimSpace(trimmed[4:])
	}
	if strings.HasPrefix(upper, "DONE:") {
		return "done", strings.TrimSpace(trimmed[5:])
	}
	return "done", trimmed
}

func runPairLoop(
	ctx context.Context,
	ch chan streamEvent,
	cfg Config,
	thinker engine.Preset,
	builder engine.Preset,
	userText string,
	promptText string,
	historyMsgs []map[string]any,
) {
	maxRounds := cfg.PairMaxRounds
	if maxRounds <= 0 {
		maxRounds = 2
	}
	schemas := tools.Schemas()
	workMsgs := make([]map[string]any, len(historyMsgs))
	copy(workMsgs, historyMsgs)

	// Step 1: Thinker plans cleanly (no tools, tight build brief)
	ch <- streamEvent{kind: "status", text: fmt.Sprintf("→ thinker(%s): planning...", thinker.Key)}
	thinkSys := "You are the Thinker/Architect paired with a Builder agent that has read_file, write_file, edit_file, bash, search_kb. " +
		"Produce a tight actionable build brief (max 8 short lines): exact goal, files/edits or commands, and one quick verification check. No fluff."
	if !cfg.UseTools {
		thinkSys = "You are the Thinker paired with a Builder agent (tools disabled). Produce a concise structured plan (max 5 short lines). No fluff."
	}
	thinkMsgs := []map[string]any{
		{"role": "system", "content": thinkSys},
		{"role": "user", "content": promptText},
	}
	planRes, err := client.StreamChat(
		ctx, thinker.Endpoint, thinker.ID, thinker.Harmony,
		thinkMsgs, nil, false, "none", 450, 0.2,
		client.Callbacks{OnContent: func(t string) { ch <- streamEvent{kind: "tok", text: t} }},
	)
	if err != nil {
		ch <- streamEvent{kind: "status", text: fmt.Sprintf("thinker unavailable (%v) — falling back to builder directly", err)}
		planRes.Content = ""
	} else {
		ch <- streamEvent{kind: "status", text: fmt.Sprintf("[thinker %s | %.2fs | %.1f tok/s | in=%d out=%d]",
			thinker.Key, planRes.Elapsed.Seconds(), planRes.TokPerSec, planRes.PromptTokens, planRes.OutputTokens)}
	}

	buildInput := promptText
	if strings.TrimSpace(planRes.Content) != "" {
		buildInput = fmt.Sprintf("%s\n\n<thinker_plan model=\"%s\">\n%s\n</thinker_plan>\nExecute the plan concisely using tools if needed, then verify.", promptText, thinker.Key, strings.TrimSpace(planRes.Content))
	}
	workMsgs[len(workMsgs)-1] = map[string]any{"role": "user", "content": buildInput}

	var toolTrace strings.Builder
	finalBuilderReply := ""
	usedTools := false

	for round := 1; round <= maxRounds; round++ {
		ch <- streamEvent{kind: "status", text: fmt.Sprintf("→ builder(%s): round %d/%d executing...", builder.Key, round, maxRounds)}
		roundDone := false
		for step := 0; step < 8; step++ {
			res, err := client.StreamChat(
				ctx, builder.Endpoint, builder.ID, builder.Harmony,
				workMsgs, schemas, cfg.UseTools, "none", cfg.MaxTokens, cfg.Temperature,
				client.Callbacks{
					OnContent:   func(t string) { ch <- streamEvent{kind: "tok", text: t} },
					OnReasoning: func(t string) { ch <- streamEvent{kind: "think", text: t} },
				},
			)
			if err != nil {
				ch <- streamEvent{kind: "done", err: err}
				return
			}
			ch <- streamEvent{kind: "status", text: fmt.Sprintf("[builder %s | %.2fs | %.1f tok/s | in=%d out=%d]",
				builder.Key, res.Elapsed.Seconds(), res.TokPerSec, res.PromptTokens, res.OutputTokens)}
			if len(res.ToolCalls) == 0 {
				finalBuilderReply = res.Content
				workMsgs = append(workMsgs, map[string]any{"role": "assistant", "content": res.Content})
				roundDone = true
				break
			}
			usedTools = true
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
			if builder.Harmony {
				assistantText := res.Content
				if assistantText == "" {
					var sb strings.Builder
					for _, tc := range res.ToolCalls {
						fmt.Fprintf(&sb, "calling %s(%s)\n", tc.Name, tc.Arguments)
					}
					assistantText = sb.String()
				}
				workMsgs = append(workMsgs, map[string]any{"role": "assistant", "content": assistantText})
			} else {
				var cVal any = res.Content
				if res.Content == "" {
					cVal = nil
				}
				workMsgs = append(workMsgs, map[string]any{"role": "assistant", "content": cVal, "tool_calls": tcJSON})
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
					if <-reply {
						out = tools.Execute(tc.Name, tc.Arguments, cfg.RagIndex)
					} else {
						out = "cancelled by user"
					}
				} else {
					out = tools.Execute(tc.Name, tc.Arguments, cfg.RagIndex)
				}
				fmt.Fprintf(&toolTrace, "%s(%s) => %s\n", tc.Name, shortPreview(tc.Arguments, 100), shortPreview(out, 240))
				if builder.Harmony {
					workMsgs = append(workMsgs, map[string]any{
						"role":    "user",
						"content": fmt.Sprintf("<tool_result name=\"%s\">\n%s\n</tool_result>", tc.Name, out),
					})
				} else {
					workMsgs = append(workMsgs, map[string]any{
						"role":         "tool",
						"tool_call_id": tc.ID,
						"content":      out,
					})
				}
			}
		}
		if !roundDone {
			ch <- streamEvent{kind: "done", messages: historyMsgs, err: fmt.Errorf("builder hit step limit")}
			return
		}
		if !usedTools || round >= maxRounds || strings.TrimSpace(planRes.Content) == "" {
			break
		}
		// Step 3: Thinker reviews the executed tool trace + Builder reply
		ch <- streamEvent{kind: "status", text: fmt.Sprintf("→ thinker(%s): reviewing build...", thinker.Key)}
		reviewMsgs := []map[string]any{
			{"role": "system", "content": "You are the Thinker reviewing a Builder's execution. Reply strictly with either `DONE: <1-line confirmation>` if the request succeeded, or `FIX: <concise exact build command/edit>` if something failed or is missing."},
			{"role": "user", "content": fmt.Sprintf("Original request: %s\n\nTool trace:\n%s\n\nBuilder summary:\n%s", userText, shortPreview(toolTrace.String(), 1800), shortPreview(finalBuilderReply, 800))},
		}
		revRes, err := client.StreamChat(
			ctx, thinker.Endpoint, thinker.ID, thinker.Harmony,
			reviewMsgs, nil, false, "none", 220, 0.1,
			client.Callbacks{OnContent: func(t string) { ch <- streamEvent{kind: "tok", text: t} }},
		)
		if err != nil {
			break
		}
		ch <- streamEvent{kind: "status", text: fmt.Sprintf("[review %s | %.2fs | %.1f tok/s | in=%d out=%d]",
			thinker.Key, revRes.Elapsed.Seconds(), revRes.TokPerSec, revRes.PromptTokens, revRes.OutputTokens)}
		verdict, detail := ParseReviewVerdict(revRes.Content)
		if verdict != "fix" || detail == "" {
			break
		}
		workMsgs = append(workMsgs, map[string]any{
			"role":    "user",
			"content": fmt.Sprintf("<thinker_fix>\n%s\n</thinker_fix>\nApply this targeted fix now and verify.", detail),
		})
	}

	// Keep conversation history clean (no injected <kb_context> / <thinker_plan> bloat)
	clean := make([]map[string]any, len(historyMsgs))
	copy(clean, historyMsgs)
	clean = append(clean, map[string]any{"role": "assistant", "content": finalBuilderReply})
	ch <- streamEvent{kind: "done", messages: clean}
}

func chunkCount(idx *rag.Index) int {
	if idx == nil {
		return 0
	}
	return len(idx.Chunks)
}
