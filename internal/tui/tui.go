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
	App            config.Config
	Preset         engine.Preset
	Think          string
	Ops            bool
	RAG            bool
	Pair           bool
	PairThinkerKey string
	PairBuilderKey string
	PairMaxRounds  int
	UseTools       bool
	ShowThinking   bool
	AutoYes        bool
	MaxTokens      int
	Temperature    float64
	SystemExtra    string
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

type turnEventMsg struct {
	ev streamEvent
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
	kind      string // "tok", "think", "phase", "tool", "tool_done", "metrics", "review", "note", "confirm", "done"
	role      string // "thinker", "builder", "assistant", "review"
	label     string
	text      string
	toolName  string
	toolArgs  string
	toolOut   string
	elapsed   time.Duration
	tokRate   float64
	promptTok int
	outTok    int
	verdict   string
	command   string
	reply     chan bool
	messages  []map[string]any
	err       error
}

type historyEntry struct {
	kind  string // "user", "role_md", "tool", "tool_out", "review", "note", "err", "plain", "md"
	role  string
	label string
	meta  string
	text  string
	extra string
}

// Model holds all UI state cleanly by value (no strings.Builder on Model).
type Model struct {
	cfg           Config
	messages      []map[string]any
	history       []historyEntry
	wrapped       []string
	wrappedJoined string
	wrapWidth     int
	md            *glamourCache
	styles        themeStyles
	vp            viewport.Model
	input         textarea.Model
	spin          spinner.Model
	width         int
	height        int
	busy          bool
	startingEngine bool
	vram          string
	clusterSnap   cluster.Snapshot
	hasCluster    bool
	showSide      bool

	streamBuf     string
	streamRole    string
	streamLabel   string
	phaseText     string
	liveThink     string
	lastRender    time.Time
	renderPending bool
	cwd           string
	cwdBase       string
	cancelFn      context.CancelFunc
	events        chan streamEvent

	promptHist       []string
	histIdx          int
	paletteIdx       int
	paletteDismissed bool
	sessionTitle     string
	lastReply        string
	lastPrompt       int
	lastTokRate      float64
	sessionName      string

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
	ta.Placeholder = "Ask anything… (tab mode · / commands · shift+tab swap)"
	ta.Focus()
	ta.SetHeight(2)
	ta.ShowLineNumbers = false
	ta.CharLimit = 8000
	styleInput(&ta, th)

	vp := viewport.New(84, 18)

	sp := spinner.New()
	sp.Spinner = spinner.Dot
	sp.Style = lipgloss.NewStyle().Foreground(th.Accent)

	if cfg.PairMaxRounds <= 0 {
		cfg.PairMaxRounds = 2
	}
	if cfg.PairThinkerKey == "" {
		cfg.PairThinkerKey = cfg.App.Cluster.ThinkerModel
	}
	if cfg.PairBuilderKey == "" {
		cfg.PairBuilderKey = cfg.App.Cluster.BuilderModel
	}

	msgs := []map[string]any{
		{"role": "system", "content": BuildSystem(cfg)},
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
		cwd:            shortenPath(cwd),
		cwdBase:        filepath.Base(cwd),
		showSide:       false, // OpenCode default: full-width clean canvas; Ctrl+B opens stats drawer
		startingEngine: cfg.Endpoint == "",
		busy:           cfg.Endpoint == "",
		histIdx:        -1,
		sessionName:    "unsaved",
	}

	if cfg.ResumeName != "" {
		if saved, err := session.Load(cfg.ResumeName); err == nil {
			m.messages = saved.Messages
			m.sessionName = saved.Name
			m.sessionTitle = saved.Name
			m.replayMessages(saved.Messages)
			m.appendEntry(historyEntry{kind: "note", text: fmt.Sprintf("resumed %s (%d msgs)", saved.Name, len(saved.Messages))})
		} else {
			m.appendEntry(historyEntry{kind: "err", text: err.Error()})
		}
	}
	return m
}

func styleInput(ta *textarea.Model, th Theme) {
	prompt := th.PromptChar
	ta.SetPromptFunc(len([]rune(prompt)), func(lineIdx int) string {
		if lineIdx == 0 {
			return prompt
		}
		return strings.Repeat(" ", len([]rune(prompt)))
	})
	ta.FocusedStyle.Prompt = lipgloss.NewStyle().Foreground(th.Accent).Bold(true)
	ta.FocusedStyle.Text = lipgloss.NewStyle().Foreground(th.Text)
	ta.FocusedStyle.Placeholder = lipgloss.NewStyle().Foreground(th.Subtle)
	ta.FocusedStyle.CursorLine = lipgloss.NewStyle()
	ta.FocusedStyle.Base = lipgloss.NewStyle().Background(th.Panel)
	ta.BlurredStyle.Prompt = lipgloss.NewStyle().Foreground(th.Subtle)
	ta.BlurredStyle.Text = lipgloss.NewStyle().Foreground(th.Muted)
	ta.BlurredStyle.Placeholder = lipgloss.NewStyle().Foreground(th.Subtle)
	ta.BlurredStyle.Base = lipgloss.NewStyle().Background(th.Panel)
}

func (m *Model) applyTheme(name string, persist bool) (string, error) {
	th := resolveTheme(name)
	m.styles = buildStyles(th)
	m.cfg.Theme = th.Name
	m.cfg.App.Theme = th.Name
	m.md = nil
	m.spin.Style = lipgloss.NewStyle().Foreground(th.Accent)
	styleInput(&m.input, th)
	m.rebuildHistory()
	if persist {
		if err := config.Save(m.cfg.App); err != nil {
			return th.Name, err
		}
	}
	return th.Name, nil
}

func (m *Model) activeMode() string {
	if m.cfg.Pair {
		return "pair"
	}
	if !m.cfg.UseTools {
		return "plan"
	}
	return "build"
}

func (m *Model) cycleMode() {
	switch m.activeMode() {
	case "pair":
		m.cfg.Pair = false
		m.cfg.UseTools = true
		if bp, ok := m.findRolePreset("builder", m.cfg.PairBuilderKey); ok && bp.Endpoint != "" {
			m.cfg.Preset = bp
			m.cfg.Endpoint = bp.Endpoint
			m.cfg.Think = NormalizeThink("none", bp)
		}
	case "build":
		m.cfg.Pair = false
		m.cfg.UseTools = false
		if tp, ok := m.findRolePreset("thinker", m.cfg.PairThinkerKey); ok && tp.Endpoint != "" {
			m.cfg.Preset = tp
			m.cfg.Endpoint = tp.Endpoint
		}
	default: // "plan" -> "pair"
		m.cfg.Pair = true
		m.cfg.UseTools = true
	}
	m.messages[0] = map[string]any{"role": "system", "content": BuildSystem(m.cfg)}
}

func (m *Model) replayMessages(msgs []map[string]any) {
	for _, msg := range msgs {
		role, _ := msg["role"].(string)
		content, _ := msg["content"].(string)
		if role == "user" && content != "" {
			m.appendEntry(historyEntry{kind: "user", text: shortPreview(content, 240)})
		} else if role == "assistant" && content != "" {
			m.appendEntry(historyEntry{kind: "role_md", role: "assistant", label: m.cfg.Preset.Key, text: content})
			m.lastReply = content
		}
	}
}

func (m *Model) rebuildHistory() {
	if len(m.history) == 0 {
		m.rewrap()
		m.renderViewport(true)
		return
	}
	m.rewrap()
	m.renderViewport(false)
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
		return lipgloss.NewStyle().MaxWidth(width).Render(line)
	}
	return line
}

func (m *Model) clearHistory() {
	m.history = nil
	m.wrapped = nil
	m.wrappedJoined = ""
	m.streamBuf = ""
	m.streamRole = ""
	m.streamLabel = ""
	m.phaseText = ""
	m.liveThink = ""
	m.lastPrompt = 0
	m.lastTokRate = 0
	m.lastReply = ""
	m.sessionTitle = ""
	m.sessionName = "unsaved"
}

func (m *Model) renderEntry(e historyEntry, width int) string {
	st := m.styles
	cardW := max(16, width)
	switch e.kind {
	case "user":
		return "\n" + st.userCard.Width(cardW).Render(e.text)
	case "role_md":
		return "\n" + m.renderRoleCard(e.role, e.label, e.meta, e.text, false, cardW)
	case "md":
		return "\n" + m.renderRoleCard("assistant", m.cfg.Preset.Key, "", e.text, false, cardW)
	case "tool":
		return st.toolLine.Render("  " + e.text)
	case "tool_out":
		return st.toolOut.Render("  " + e.text)
	case "review":
		icon := "✓"
		card := st.reviewDone
		if e.extra == "fix" {
			icon = "↻"
			card = st.reviewFix
		}
		head := fmt.Sprintf("%s Review · %s", icon, e.label)
		if e.meta != "" {
			head += "  " + e.meta
		}
		body := head
		if strings.TrimSpace(e.text) != "" {
			body += " — " + shortPreview(e.text, max(24, cardW-len(head)-6))
		}
		return "\n" + card.Width(cardW).Render(body)
	case "note":
		lines := strings.Split(e.text, "\n")
		for i, l := range lines {
			lines[i] = "  " + l
		}
		return st.dim.Width(cardW).Render(strings.Join(lines, "\n"))
	case "err":
		return st.err.Width(cardW).Render("  ✗ " + e.text)
	default:
		return wrapPlain(e.text, width)
	}
}

func (m *Model) renderRoleCard(role, label, meta, content string, streaming bool, width int) string {
	st := m.styles
	var headStyle lipgloss.Style
	var cardStyle lipgloss.Style
	var glyph, title string
	switch role {
	case "thinker":
		headStyle = st.thinkerLabel
		cardStyle = st.thinkerCard
		glyph = "◆"
		title = "Thinker"
	case "builder":
		headStyle = st.builderLabel
		cardStyle = st.builderCard
		glyph = "▸"
		title = "Builder"
	default:
		headStyle = st.builderLabel
		cardStyle = st.builderCard
		glyph = "▸"
		title = "juthi"
	}
	header := headStyle.Render(glyph + " " + title)
	if label != "" {
		header += st.subtle.Render(" · " + label)
	}
	if meta != "" {
		header += st.subtle.Render("  " + meta)
	}
	body := content
	if streaming {
		body = content + "▍"
	} else {
		body = m.renderMarkdown(content)
	}
	return cardStyle.Width(max(16, width)).Render(header + "\n" + body)
}

func (m *Model) appendEntry(e historyEntry) {
	m.history = append(m.history, e)
	if m.wrapWidth != m.vp.Width {
		m.rewrap()
	} else {
		w := m.renderEntry(e, m.vp.Width)
		m.wrapped = append(m.wrapped, w)
		if len(m.wrapped) == 1 {
			m.wrappedJoined = w
		} else {
			m.wrappedJoined += "\n" + w
		}
	}
	m.renderViewport(m.vp.AtBottom() || e.kind == "user" || e.kind == "note" || e.kind == "err" || e.kind == "tool")
}

func (m *Model) appendPlain(line string) {
	m.appendEntry(historyEntry{kind: "plain", text: line})
}

func (m *Model) appendMarkdown(content string) {
	m.appendEntry(historyEntry{kind: "md", text: content})
}

func (m *Model) rewrap() {
	m.wrapped = make([]string, len(m.history))
	for i, e := range m.history {
		m.wrapped[i] = m.renderEntry(e, m.vp.Width)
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
			tline := wrapPlain(m.styles.think.Render("  thinking · "+shortPreview(m.liveThink, max(20, m.vp.Width-14))), m.vp.Width)
			if content != "" {
				content += "\n"
			}
			content += tline
		}
		if m.streamBuf != "" {
			if content != "" {
				content += "\n"
			}
			content += "\n" + m.renderRoleCard(m.streamRole, m.streamLabel, "", m.streamBuf, true, m.vp.Width)
		}
	}
	m.vp.SetContent(strings.TrimPrefix(content, "\n"))
	if wasAtBottom {
		m.vp.GotoBottom()
	}
}

func (m *Model) readingWidth() int {
	if m.width <= 0 {
		return 84
	}
	avail := m.width - 4
	if m.showSide && m.width >= 104 {
		avail -= 29
	}
	if avail > 96 {
		avail = 96
	}
	if avail < 20 {
		avail = 20
	}
	return avail
}

func (m *Model) relayout() {
	if m.width <= 0 || m.height <= 0 {
		return
	}
	colW := m.readingWidth()
	// Reserve: topBar(1) + composer(5) + statusBar(1) = 7
	bodyH := m.height - 7
	if bodyH < 5 {
		bodyH = 5
	}
	m.vp.Width = colW
	m.vp.Height = bodyH
	m.input.SetWidth(max(16, colW-5))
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
		case "confirm":
			return confirmReqMsg{command: ev.command, reply: ev.reply}
		case "done":
			return turnDoneMsg{messages: ev.messages, err: ev.err}
		default:
			return turnEventMsg{ev: ev}
		}
	}
}

func (m *Model) startTurn(userText string) tea.Cmd {
	m.promptHist = append(m.promptHist, userText)
	m.histIdx = -1
	m.paletteDismissed = false
	if m.sessionTitle == "" {
		m.sessionTitle = shortPreview(userText, 38)
	}
	m.busy = true
	m.streamBuf = ""
	m.liveThink = ""
	m.streamRole = "assistant"
	m.streamLabel = m.cfg.Preset.Key
	m.phaseText = "thinking"
	m.lastRender = time.Time{}
	m.renderPending = false
	m.appendEntry(historyEntry{kind: "user", text: userText})

	promptText := userText
	if m.cfg.RAG && m.cfg.RagIndex != nil {
		hits := m.cfg.RagIndex.Search(userText, 3)
		if len(hits) > 0 {
			var src []string
			for _, h := range hits {
				src = append(src, fmt.Sprintf("%s:L%d-%d", filepath.Base(h.Chunk.Source), h.Chunk.StartLine, h.Chunk.EndLine))
			}
			m.appendEntry(historyEntry{kind: "note", text: "rag · " + strings.Join(src, "  ")})
			ctxText := rag.FormatHits(hits)
			if len(ctxText) > 3600 {
				ctxText = ctxText[:3600]
			}
			promptText = fmt.Sprintf("<kb_context>\n%s\n</kb_context>\n\n%s", ctxText, userText)
		}
	}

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
	wantPair := cfg.Pair && hasThinker && hasBuilder && thinkerP.Endpoint != "" && builderP.Endpoint != "" && thinkerP.Key != builderP.Key

	go func() {
		defer close(ch)
		if wantPair {
			tEP, tOK, _, _ := engine.ResolveEndpoint(thinkerP)
			bEP, bOK, _, _ := engine.ResolveEndpoint(builderP)
			if tOK && bOK {
				thinkerP.Endpoint = tEP
				builderP.Endpoint = bEP
				runPairLoop(ctx, ch, cfg, thinkerP, builderP, userText, promptText, msgs)
				return
			}
			if bOK {
				ch <- streamEvent{kind: "note", text: fmt.Sprintf("auto-solo: thinker (%s) offline → running %s solo", thinkerP.Key, builderP.Key)}
				cfg.Preset = builderP
				cfg.Endpoint = bEP
				cfg.Think = EffectiveEffort(builderP, "")
				cfg.MaxTokens = EffectiveMaxTokens(builderP, cfg.MaxTokens)
				cfg.Temperature = EffectiveTemp(builderP, cfg.Temperature)
			} else if tOK {
				ch <- streamEvent{kind: "note", text: fmt.Sprintf("auto-solo: builder (%s) offline → running %s solo", builderP.Key, thinkerP.Key)}
				cfg.Preset = thinkerP
				cfg.Endpoint = tEP
				cfg.Think = EffectiveEffort(thinkerP, "")
				cfg.MaxTokens = EffectiveMaxTokens(thinkerP, cfg.MaxTokens)
				cfg.Temperature = EffectiveTemp(thinkerP, cfg.Temperature)
			} else {
				ch <- streamEvent{kind: "done", err: fmt.Errorf("both thinker (%s) and builder (%s) are unreachable — run `juthi doctor`", thinkerP.Key, builderP.Key)}
				return
			}
		} else if cfg.Preset.Endpoint != "" {
			if ep, ok, _, _ := engine.ResolveEndpoint(cfg.Preset); ok {
				cfg.Endpoint = ep
			}
		}
		role := "builder"
		if !cfg.UseTools {
			role = "thinker"
		}
		ch <- streamEvent{kind: "phase", role: role, label: cfg.Preset.Key, text: fmt.Sprintf("%s working", cfg.Preset.Key)}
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
				kind:      "metrics",
				role:      role,
				label:     cfg.Preset.Key,
				elapsed:   res.Elapsed,
				tokRate:   res.TokPerSec,
				promptTok: res.PromptTokens,
				outTok:    res.OutputTokens,
			}
			if len(res.ToolCalls) == 0 {
				msgs = append(msgs, map[string]any{"role": "assistant", "content": res.Content})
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
				ch <- streamEvent{kind: "tool", toolName: tc.Name, toolArgs: tc.Arguments}
				out := execToolConfirm(ch, cfg, tc)
				ch <- streamEvent{kind: "tool_done", toolName: tc.Name, toolOut: out}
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

func execToolConfirm(ch chan streamEvent, cfg Config, tc client.ToolCall) string {
	if tc.Name == "bash" && !cfg.AutoYes {
		var parsed struct {
			Command string `json:"command"`
		}
		_ = json.Unmarshal([]byte(tc.Arguments), &parsed)
		reply := make(chan bool, 1)
		ch <- streamEvent{kind: "confirm", command: parsed.Command, reply: reply}
		if !<-reply {
			return "cancelled by user"
		}
	}
	return tools.Execute(tc.Name, tc.Arguments, cfg.RagIndex)
}

func (m Model) handleSlash(line string) (Model, tea.Cmd) {
	parts := strings.Fields(line)
	if len(parts) == 0 {
		return m, nil
	}
	m.paletteDismissed = false
	switch parts[0] {
	case "/quit", "/exit", "/q":
		return m, tea.Quit
	case "/help":
		m.appendEntry(historyEntry{kind: "note", text:
			"Modes:    Tab cycles Pair → Build → Plan · Shift+Tab swaps Thinker ⇄ Builder\n" +
				"Pair:     /pair [thinker builder] · /swap · ctrl+p toggle pair\n" +
				"Cluster:  /thinker · /builder · /moe · /plan <task> · /all <prompt> · /ask <agent> <prompt> · /cluster\n" +
				"Model:    /model <key> · /think off|low|med|high · /temp <0..2> · /max-tokens <N> · /show-think\n" +
				"Context:  /rag · /ops · /tools · /add <file> · /cd <dir> · /compact · /clear · /panel\n" +
				"Sessions: /save [name] · /load <name> · /sessions · /export <file.md> · /copy · /theme <name>\n" +
				"Keys:     / commands · ctrl+b stats drawer · ctrl+r rag · ctrl+l clear · ctrl+c cancel/quit"})
	case "/pair":
		if len(parts) >= 3 {
			tp, ok1 := engine.ParsePreset(m.cfg.App, parts[1])
			bp, ok2 := engine.ParsePreset(m.cfg.App, parts[2])
			if !ok1 || !ok2 {
				m.appendEntry(historyEntry{kind: "err", text: "usage: /pair <thinker_key> <builder_key>"})
				return m, nil
			}
			m.cfg.PairThinkerKey = tp.Key
			m.cfg.PairBuilderKey = bp.Key
			m.cfg.Pair = true
			m.cfg.UseTools = true
			m.appendEntry(historyEntry{kind: "note", text: fmt.Sprintf("pair ON · %s ⇄ %s", tp.Key, bp.Key)})
			return m, nil
		}
		m.cfg.Pair = !m.cfg.Pair
		if m.cfg.Pair {
			m.cfg.UseTools = true
		}
		m.appendEntry(historyEntry{kind: "note", text: fmt.Sprintf("pair mode: %v (%s)", m.cfg.Pair, pairLabel(m.cfg))})
	case "/swap":
		m.cfg.PairThinkerKey, m.cfg.PairBuilderKey = m.cfg.PairBuilderKey, m.cfg.PairThinkerKey
		m.cfg.Pair = true
		m.cfg.UseTools = true
		m.appendEntry(historyEntry{kind: "note", text: fmt.Sprintf("swapped · Thinker=%s ⇄ Builder=%s", m.cfg.PairThinkerKey, m.cfg.PairBuilderKey)})
	case "/thinker":
		return m.switchByRole("thinker", m.cfg.App.Cluster.ThinkerModel)
	case "/builder":
		return m.switchByRole("builder", m.cfg.App.Cluster.BuilderModel)
	case "/moe":
		return m.switchByRole("moe", m.cfg.App.Cluster.MoEModel)
	case "/cluster":
		m.appendEntry(historyEntry{kind: "note", text: "probing both laptops…"})
		return m, clusterCmd(m.cfg.App, true)
	case "/plan":
		task := strings.TrimSpace(strings.TrimPrefix(line, "/plan"))
		if task == "" {
			m.appendEntry(historyEntry{kind: "err", text: "usage: /plan <task>"})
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
		m.phaseText = fmt.Sprintf("Thinker (%s) planning", p.Key)
		m.appendEntry(historyEntry{kind: "user", text: "/plan " + task})
		return m, func() tea.Msg {
			msgs := []map[string]any{
				{"role": "system", "content": "You are the Architect/Thinker. Produce a concise numbered implementation plan (max 7 bullets) with exact files/commands. No fluff."},
				{"role": "user", "content": task},
			}
			res, err := client.StreamChat(context.Background(), ep, p.ID, p.Harmony, msgs, nil, false, "none", 600, 0.2, client.Callbacks{})
			return planDoneMsg{task: task, model: p.Key, plan: res.Content, tps: res.TokPerSec, err: err}
		}
	case "/all", "/broadcast":
		prompt := strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(line, "/broadcast"), "/all"))
		if prompt == "" {
			m.appendEntry(historyEntry{kind: "err", text: "usage: /all <prompt>"})
			return m, nil
		}
		m.busy = true
		m.phaseText = "asking all 4 agents"
		appCfg := m.cfg.App
		m.appendEntry(historyEntry{kind: "user", text: "/all " + prompt})
		return m, func() tea.Msg {
			replies := cluster.Broadcast(context.Background(), appCfg, cluster.DefaultTargets(), prompt, "plan")
			return broadcastDoneMsg{prompt: prompt, replies: replies}
		}
	case "/ask":
		if len(parts) < 3 {
			m.appendEntry(historyEntry{kind: "err", text: "usage: /ask <desktop:agy|juthi:agy|juthi:qwen|juthi:opencode> <prompt>"})
			return m, nil
		}
		target := parts[1]
		prompt := strings.TrimSpace(strings.Join(parts[2:], " "))
		m.busy = true
		m.phaseText = "asking " + target
		appCfg := m.cfg.App
		m.appendEntry(historyEntry{kind: "user", text: fmt.Sprintf("/ask %s %s", target, prompt)})
		return m, func() tea.Msg {
			rep := cluster.AskOne(context.Background(), appCfg, target, prompt, "plan")
			return broadcastDoneMsg{prompt: prompt, replies: []cluster.AgentReply{rep}}
		}
	case "/theme":
		if len(parts) < 2 {
			m.appendEntry(historyEntry{kind: "note", text: "theme: " + m.styles.theme.Name + " (" + strings.Join(ThemeNames(), ", ") + ")"})
			return m, nil
		}
		target := strings.ToLower(strings.TrimSpace(parts[1]))
		if _, ok := themes[target]; !ok {
			m.appendEntry(historyEntry{kind: "err", text: "unknown theme `" + parts[1] + "` (" + strings.Join(ThemeNames(), ", ") + ")"})
			return m, nil
		}
		name, err := m.applyTheme(target, true)
		if err != nil {
			m.appendEntry(historyEntry{kind: "err", text: "theme applied, save failed: " + err.Error()})
		} else {
			m.appendEntry(historyEntry{kind: "note", text: "theme -> " + name})
		}
	case "/guide":
		m.appendEntry(historyEntry{kind: "note", text:
			"Low-VRAM guide:\n" +
				"  1. Sparse MoE + --n-cpu-moe N keeps active params on GPU\n" +
				"  2. Skip unused mmproj projectors (~1 GB VRAM saved)\n" +
				"  3. Set -t to physical cores only\n" +
				"  4. Keep -fa on -ctk q8_0 -ctv q8_0\n" +
				"  5. Use BM25 RAG (0 VRAM, <1 ms) with `juthi kb add <dir>`"})
	case "/panel":
		m.showSide = !m.showSide
		m.relayout()
	case "/temp":
		if len(parts) > 1 {
			v, err := strconv.ParseFloat(parts[1], 64)
			if err != nil || v < 0 || v > 2 {
				m.appendEntry(historyEntry{kind: "err", text: "usage: /temp <0.0..2.0>"})
				return m, nil
			}
			m.cfg.Temperature = v
		}
		m.appendEntry(historyEntry{kind: "note", text: fmt.Sprintf("temperature: %.2f", m.cfg.Temperature)})
	case "/max-tokens":
		if len(parts) > 1 {
			v, err := strconv.Atoi(parts[1])
			if err != nil || v < 16 || v > 16384 {
				m.appendEntry(historyEntry{kind: "err", text: "usage: /max-tokens <16..16384>"})
				return m, nil
			}
			m.cfg.MaxTokens = v
		}
		m.appendEntry(historyEntry{kind: "note", text: fmt.Sprintf("max-tokens: %d", m.cfg.MaxTokens)})
	case "/yes":
		m.cfg.AutoYes = !m.cfg.AutoYes
		m.appendEntry(historyEntry{kind: "note", text: fmt.Sprintf("auto-approve bash: %v", m.cfg.AutoYes)})
	case "/clear":
		m.messages = []map[string]any{{"role": "system", "content": BuildSystem(m.cfg)}}
		m.clearHistory()
	case "/rag":
		m.toggleRAG()
	case "/ops":
		m.cfg.Ops = !m.cfg.Ops
		m.messages[0] = map[string]any{"role": "system", "content": BuildSystem(m.cfg)}
		m.appendEntry(historyEntry{kind: "note", text: fmt.Sprintf("ops context: %v", m.cfg.Ops)})
	case "/tools":
		m.cfg.UseTools = !m.cfg.UseTools
		m.messages[0] = map[string]any{"role": "system", "content": BuildSystem(m.cfg)}
		m.appendEntry(historyEntry{kind: "note", text: fmt.Sprintf("tools: %v", m.cfg.UseTools)})
	case "/show-think":
		m.cfg.ShowThinking = !m.cfg.ShowThinking
		m.appendEntry(historyEntry{kind: "note", text: fmt.Sprintf("show-think: %v", m.cfg.ShowThinking)})
	case "/think":
		if len(parts) > 1 {
			m.cfg.Think = NormalizeThink(parts[1], m.cfg.Preset)
			m.messages[0] = map[string]any{"role": "system", "content": BuildSystem(m.cfg)}
		}
		m.appendEntry(historyEntry{kind: "note", text: "think: " + m.cfg.Think})
	case "/cd":
		if len(parts) < 2 {
			cwd, _ := os.Getwd()
			m.appendEntry(historyEntry{kind: "note", text: "cwd: " + cwd})
			return m, nil
		}
		target := expandHome(strings.TrimSpace(strings.TrimPrefix(line, "/cd")))
		if err := os.Chdir(target); err != nil {
			m.appendEntry(historyEntry{kind: "err", text: "cd failed: " + err.Error()})
			return m, nil
		}
		cwd, _ := os.Getwd()
		m.cwd = shortenPath(cwd)
		m.cwdBase = filepath.Base(cwd)
		m.messages[0] = map[string]any{"role": "system", "content": BuildSystem(m.cfg)}
		m.appendEntry(historyEntry{kind: "note", text: "cwd -> " + m.cwd})
	case "/add":
		if len(parts) < 2 {
			m.appendEntry(historyEntry{kind: "err", text: "usage: /add <file-path>"})
			return m, nil
		}
		fpath := expandHome(strings.TrimSpace(strings.TrimPrefix(line, "/add")))
		data, err := os.ReadFile(fpath)
		if err != nil {
			m.appendEntry(historyEntry{kind: "err", text: "read failed: " + err.Error()})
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
		m.appendEntry(historyEntry{kind: "tool", text: fmt.Sprintf("+ attach %s (%d B)", fpath, len(data))})
	case "/compact":
		if len(m.messages) <= 5 {
			m.appendEntry(historyEntry{kind: "note", text: "context already small"})
			return m, nil
		}
		before := len(m.messages)
		keep := m.messages[len(m.messages)-4:]
		m.messages = append([]map[string]any{m.messages[0]}, keep...)
		m.appendEntry(historyEntry{kind: "note", text: fmt.Sprintf("compacted %d -> %d messages", before, len(m.messages))})
	case "/save":
		name := "last"
		if len(parts) > 1 {
			name = parts[1]
		}
		p, err := session.Save(name, m.cfg.Preset.ID, m.messages)
		if err != nil {
			m.appendEntry(historyEntry{kind: "err", text: "save failed: " + err.Error()})
			return m, nil
		}
		m.sessionName = name
		m.sessionTitle = name
		m.appendEntry(historyEntry{kind: "note", text: "saved -> " + p})
	case "/load":
		if len(parts) < 2 {
			m.appendEntry(historyEntry{kind: "err", text: "usage: /load <name>"})
			return m, nil
		}
		saved, err := session.Load(parts[1])
		if err != nil {
			m.appendEntry(historyEntry{kind: "err", text: err.Error()})
			return m, nil
		}
		m.messages = saved.Messages
		m.clearHistory()
		m.sessionName = saved.Name
		m.sessionTitle = saved.Name
		m.replayMessages(saved.Messages)
		m.appendEntry(historyEntry{kind: "note", text: fmt.Sprintf("loaded %s (%d msgs)", saved.Name, len(saved.Messages))})
	case "/sessions":
		list, err := session.List()
		if err != nil || len(list) == 0 {
			m.appendEntry(historyEntry{kind: "note", text: "no saved sessions yet (/save <name>)"})
			return m, nil
		}
		for _, s := range list {
			m.appendEntry(historyEntry{kind: "note", text: fmt.Sprintf("%s · %s · %d msgs · %s", s.Name, s.Model, len(s.Messages), s.UpdatedAt)})
		}
	case "/export":
		if len(parts) < 2 {
			m.appendEntry(historyEntry{kind: "err", text: "usage: /export <file.md>"})
			return m, nil
		}
		out := expandHome(strings.TrimSpace(strings.TrimPrefix(line, "/export")))
		if err := session.ExportMarkdown(out, m.cfg.Preset.ID, m.messages); err != nil {
			m.appendEntry(historyEntry{kind: "err", text: "export failed: " + err.Error()})
			return m, nil
		}
		m.appendEntry(historyEntry{kind: "note", text: "exported -> " + out})
	case "/copy":
		if m.lastReply == "" {
			m.appendEntry(historyEntry{kind: "note", text: "no reply yet to copy"})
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
			m.appendEntry(historyEntry{kind: "note", text: "copied last reply"})
		} else {
			m.appendEntry(historyEntry{kind: "note", text: "saved -> " + fallback})
		}
	case "/status":
		m.vram = engine.VRAMUsage()
		m.appendEntry(historyEntry{kind: "note", text: fmt.Sprintf("mode=%s · model=%s · vram=%s · temp=%.2f · rag=%d · endpoint=%s",
			m.activeMode(), m.cfg.Preset.ID, m.vram, m.cfg.Temperature, chunkCount(m.cfg.RagIndex), m.cfg.Endpoint)})
	case "/stop":
		_ = engine.Stop(m.cfg.App)
		return m, tea.Quit
	case "/index":
		m.busy = true
		m.phaseText = "indexing KB"
		appCfg := m.cfg.App
		return m, func() tea.Msg {
			t0 := time.Now()
			idx, err := rag.Build(rag.DefaultPaths(appCfg), appCfg.RouterBackupDir)
			return indexDoneMsg{idx: idx, dur: time.Since(t0), err: err}
		}
	case "/search":
		q := strings.TrimSpace(strings.TrimPrefix(line, "/search"))
		if q == "" {
			m.appendEntry(historyEntry{kind: "err", text: "usage: /search <query>"})
			return m, nil
		}
		if m.cfg.RagIndex == nil {
			idx, err := rag.Load()
			if err != nil {
				m.appendEntry(historyEntry{kind: "err", text: err.Error()})
				return m, nil
			}
			m.cfg.RagIndex = idx
		}
		t0 := time.Now()
		hits := m.cfg.RagIndex.Search(q, 4)
		m.appendEntry(historyEntry{kind: "note", text: fmt.Sprintf("%d hits in %.2f ms", len(hits), float64(time.Since(t0).Microseconds())/1000.0)})
		for _, h := range hits {
			m.appendEntry(historyEntry{kind: "tool", text: fmt.Sprintf("? %s:%d-%d (%.1f)", h.Chunk.Source, h.Chunk.StartLine, h.Chunk.EndLine, h.Score)})
		}
	case "/model":
		if len(parts) < 2 {
			var keys []string
			for _, mc := range m.cfg.App.Models {
				keys = append(keys, mc.Key)
			}
			m.appendEntry(historyEntry{kind: "note", text: "models: " + strings.Join(keys, " · ")})
			return m, nil
		}
		p, ok := engine.ParsePreset(m.cfg.App, parts[1])
		if !ok {
			m.appendEntry(historyEntry{kind: "err", text: "unknown model `" + parts[1] + "`"})
			return m, nil
		}
		m.busy = true
		m.phaseText = "switching to " + p.Key
		appCfg := m.cfg.App
		return m, func() tea.Msg {
			ep, err := engine.Start(appCfg, p, nil)
			return engineReadyMsg{preset: p, endpoint: ep, vram: engine.VRAMUsage(), err: err}
		}
	default:
		m.appendEntry(historyEntry{kind: "err", text: "unknown command `" + parts[0] + "` (/help)"})
	}
	return m, nil
}

func (m *Model) toggleRAG() {
	m.cfg.RAG = !m.cfg.RAG
	if m.cfg.RAG && m.cfg.RagIndex == nil {
		if idx, err := rag.Load(); err == nil {
			m.cfg.RagIndex = idx
		} else {
			m.appendEntry(historyEntry{kind: "err", text: "RAG index missing — run /index"})
		}
	}
	m.appendEntry(historyEntry{kind: "note", text: fmt.Sprintf("rag: %v", m.cfg.RAG)})
}

func (m *Model) flushStream(meta string) {
	if m.liveThink != "" && m.cfg.ShowThinking {
		m.appendEntry(historyEntry{kind: "note", text: "thinking · " + shortPreview(m.liveThink, 240)})
	}
	m.liveThink = ""
	if strings.TrimSpace(m.streamBuf) != "" {
		m.lastReply = m.streamBuf
		role := m.streamRole
		if role == "" {
			role = "assistant"
		}
		label := m.streamLabel
		if label == "" {
			label = m.cfg.Preset.Key
		}
		m.appendEntry(historyEntry{kind: "role_md", role: role, label: label, meta: meta, text: m.streamBuf})
		m.streamBuf = ""
	}
}

func (m Model) activePalette() []slashCmd {
	if m.busy || m.paletteDismissed {
		return nil
	}
	return filterCommands(m.input.Value())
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
		if msg.manual && !m.startingEngine {
			peerO := "off"
			if s.PeerOllamaUp {
				peerO = fmt.Sprintf("up (%dms)", s.PeerOllamaMs)
			}
			m.appendEntry(historyEntry{kind: "note", text: fmt.Sprintf("%s ollama=%v br=%v  ·  %s ollama=%s br=%v",
				s.LocalNode, s.LocalOllamaUp, s.LocalBridgeUp, s.PeerNode, peerO, s.PeerBridgeUp)})
		}
		return m, nil

	case planDoneMsg:
		m.busy = false
		m.phaseText = ""
		if msg.err != nil {
			m.appendEntry(historyEntry{kind: "err", text: "plan: " + msg.err.Error()})
			return m, nil
		}
		m.appendEntry(historyEntry{kind: "role_md", role: "thinker", label: msg.model, meta: fmt.Sprintf("%.1f t/s", msg.tps), text: msg.plan})
		m.lastReply = msg.plan
		m.messages = append(m.messages,
			map[string]any{"role": "user", "content": msg.task},
			map[string]any{"role": "assistant", "content": msg.plan},
		)
		return m, nil

	case broadcastDoneMsg:
		m.busy = false
		m.phaseText = ""
		var sb strings.Builder
		for _, r := range msg.replies {
			st := "ok"
			if !r.OK {
				st = "err"
			}
			fmt.Fprintf(&sb, "### %s (%s · %.1fs)\n%s\n\n", r.Target, st, r.Elapsed.Seconds(), r.Text)
		}
		md := strings.TrimSpace(sb.String())
		m.appendEntry(historyEntry{kind: "role_md", role: "assistant", label: "all agents", text: md})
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

	case turnEventMsg:
		ev := msg.ev
		switch ev.kind {
		case "phase":
			m.flushStream("")
			m.streamRole = ev.role
			m.streamLabel = ev.label
			m.phaseText = ev.text
		case "metrics":
			if ev.promptTok > 0 {
				m.lastPrompt = ev.promptTok
			}
			if ev.tokRate > 0 {
				m.lastTokRate = ev.tokRate
			}
			meta := fmt.Sprintf("%.1fs · %.1f t/s", ev.elapsed.Seconds(), ev.tokRate)
			m.flushStream(meta)
		case "tool":
			m.flushStream("")
			m.appendEntry(historyEntry{kind: "tool", text: formatToolCall(ev.toolName, ev.toolArgs)})
		case "tool_done":
			if line := formatToolResult(ev.toolOut); line != "" {
				m.appendEntry(historyEntry{kind: "tool_out", text: line})
			}
		case "review":
			m.streamBuf = ""
			m.liveThink = ""
			meta := fmt.Sprintf("%.1fs · %.1f t/s", ev.elapsed.Seconds(), ev.tokRate)
			m.appendEntry(historyEntry{kind: "review", label: ev.label, meta: meta, text: ev.text, extra: ev.verdict})
		case "note":
			m.flushStream("")
			m.appendEntry(historyEntry{kind: "note", text: ev.text})
		}
		return m, waitEvent(m.events)

	case confirmReqMsg:
		c := msg
		m.pendingConfirm = &c
		return m, nil

	case turnDoneMsg:
		m.busy = false
		m.phaseText = ""
		m.pendingConfirm = nil
		if len(msg.messages) > 0 {
			m.messages = msg.messages
		}
		m.flushStream("")
		if msg.err != nil {
			m.appendEntry(historyEntry{kind: "err", text: msg.err.Error()})
		}
		if m.autoCompact() {
			m.appendEntry(historyEntry{kind: "note", text: "auto-compact: trimmed older tool outputs"})
		}
		if len(m.messages) > 1 {
			saveTarget := m.sessionName
			if saveTarget == "" || saveTarget == "unsaved" {
				saveTarget = "last"
			}
			_, _ = session.Save(saveTarget, m.cfg.Preset.ID, m.messages)
		}
		m.renderViewport(false)
		return m, tea.Batch(vramCmd, clusterCmd(m.cfg.App, false))

	case engineReadyMsg:
		wasStarting := m.startingEngine
		m.startingEngine = false
		m.busy = false
		m.phaseText = ""
		if msg.err != nil {
			m.appendEntry(historyEntry{kind: "err", text: "engine: " + msg.err.Error()})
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
			m.appendEntry(historyEntry{kind: "note", text: fmt.Sprintf("active model -> %s (think=%s)", msg.preset.Key, m.cfg.Think)})
		}
		return m, nil

	case ragLoadedMsg:
		if msg.err == nil {
			m.cfg.RagIndex = msg.idx
		}
		return m, nil

	case indexDoneMsg:
		m.busy = false
		m.phaseText = ""
		if msg.err != nil {
			m.appendEntry(historyEntry{kind: "err", text: "index: " + msg.err.Error()})
			return m, nil
		}
		m.cfg.RagIndex = msg.idx
		m.appendEntry(historyEntry{kind: "note", text: fmt.Sprintf("indexed %d files (%d chunks) in %.2fs", msg.idx.FileCount, len(msg.idx.Chunks), msg.dur.Seconds())})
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

		palette := m.activePalette()
		if len(palette) > 0 {
			if m.paletteIdx >= len(palette) {
				m.paletteIdx = len(palette) - 1
			}
			if m.paletteIdx < 0 {
				m.paletteIdx = 0
			}
			switch msg.String() {
			case "up":
				if m.paletteIdx > 0 {
					m.paletteIdx--
				} else {
					m.paletteIdx = len(palette) - 1
				}
				return m, nil
			case "down":
				if m.paletteIdx < len(palette)-1 {
					m.paletteIdx++
				} else {
					m.paletteIdx = 0
				}
				return m, nil
			case "esc":
				m.paletteDismissed = true
				return m, nil
			case "tab":
				sel := palette[m.paletteIdx]
				fill := sel.Name
				if sel.NeedsArgs {
					fill += " "
				}
				m.input.SetValue(fill)
				m.input.CursorEnd()
				m.paletteIdx = 0
				return m, nil
			case "enter":
				sel := palette[m.paletteIdx]
				typed := strings.TrimSpace(m.input.Value())
				if sel.NeedsArgs && typed != sel.Name {
					m.input.SetValue(sel.Name + " ")
					m.input.CursorEnd()
					return m, nil
				}
				m.input.Reset()
				m.paletteIdx = 0
				if sel.NeedsArgs {
					m.input.SetValue(sel.Name + " ")
					m.input.CursorEnd()
					return m, nil
				}
				return m.handleSlash(sel.Name)
			}
		}

		switch msg.String() {
		case "ctrl+c":
			if m.busy && m.cancelFn != nil {
				m.cancelFn()
				m.appendEntry(historyEntry{kind: "note", text: "cancelled"})
				return m, nil
			}
			return m, tea.Quit
		case "esc":
			if m.busy && m.cancelFn != nil {
				m.cancelFn()
				m.appendEntry(historyEntry{kind: "note", text: "cancelled"})
				return m, nil
			}
			return m, nil
		case "tab":
			if !m.busy {
				m.cycleMode()
			}
			return m, nil
		case "shift+tab":
			if !m.busy {
				m.cfg.PairThinkerKey, m.cfg.PairBuilderKey = m.cfg.PairBuilderKey, m.cfg.PairThinkerKey
				m.cfg.Pair = true
				m.cfg.UseTools = true
			}
			return m, nil
		case "ctrl+p":
			m.cfg.Pair = !m.cfg.Pair
			if m.cfg.Pair {
				m.cfg.UseTools = true
			}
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
			m.appendEntry(historyEntry{kind: "note", text: fmt.Sprintf("ops: %v", m.cfg.Ops)})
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
			m.appendEntry(historyEntry{kind: "note", text: "think: " + m.cfg.Think})
			return m, nil
		case "ctrl+l":
			m.messages = []map[string]any{{"role": "system", "content": BuildSystem(m.cfg)}}
			m.clearHistory()
			return m, nil
		case "up":
			if !m.busy && len(m.promptHist) > 0 && !strings.Contains(m.input.Value(), "\n") {
				if m.histIdx < 0 {
					m.histIdx = len(m.promptHist) - 1
				} else if m.histIdx > 0 {
					m.histIdx--
				}
				m.input.SetValue(m.promptHist[m.histIdx])
				m.input.CursorEnd()
				return m, nil
			}
		case "down":
			if !m.busy && m.histIdx >= 0 && !strings.Contains(m.input.Value(), "\n") {
				if m.histIdx < len(m.promptHist)-1 {
					m.histIdx++
					m.input.SetValue(m.promptHist[m.histIdx])
					m.input.CursorEnd()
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
			m.paletteDismissed = false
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

	prev := m.input.Value()
	var cmd tea.Cmd
	m.input, cmd = m.input.Update(msg)
	if m.input.Value() != prev {
		m.paletteDismissed = false
		m.paletteIdx = 0
	}
	return m, cmd
}

func (m Model) modeSummary() (label string, modelText string, style lipgloss.Style, border lipgloss.Color) {
	st := m.styles
	th := st.theme
	switch m.activeMode() {
	case "pair":
		return "Pair", pairLabel(m.cfg), st.modePair, th.Secondary
	case "plan":
		return "Plan", m.cfg.Preset.Key, st.modePlan, th.Amber
	default:
		return "Build", m.cfg.Preset.Key, st.modeBuild, th.Accent
	}
}

func (m Model) renderComposer(width int) string {
	st := m.styles
	th := st.theme
	if m.pendingConfirm != nil {
		return st.confirmBox.Width(max(18, width-2)).Render(
			fmt.Sprintf("Allow bash?   $ %s    [y] Run   [n] Cancel", shortPreview(m.pendingConfirm.command, max(16, width-40))),
		)
	}

	modeName, modelText, modeStyle, accent := m.modeSummary()
	innerW := max(16, width-4)
	left := modeStyle.Render(modeName) + st.subtle.Render("  "+shortPreview(modelText, max(10, innerW-24)))
	if m.cfg.RAG {
		left += st.subtle.Render(" · rag")
	}
	if m.cfg.AutoYes {
		left += lipgloss.NewStyle().Foreground(th.Amber).Render(" · auto-y")
	}
	if m.cfg.Think != "" && m.cfg.Think != "none" && !m.cfg.Pair {
		left += st.subtle.Render(" · think:" + m.cfg.Think)
	}

	var right string
	if m.busy && m.phaseText != "" {
		right = lipgloss.NewStyle().Foreground(th.Amber).Render(m.spin.View() + " " + m.phaseText)
	} else {
		right = st.subtle.Render("tab mode · / cmds")
	}

	gap := innerW - lipgloss.Width(left) - lipgloss.Width(right)
	var metaLine string
	if gap >= 2 {
		metaLine = left + strings.Repeat(" ", gap) + right
	} else {
		metaLine = truncateRunes(left, innerW)
	}

	box := st.composer.BorderForeground(accent).Width(max(18, width-2))
	if m.busy {
		box = st.composerBusy.Width(max(18, width-2))
	}
	body := m.input.View() + "\n" + metaLine
	return box.Render(body)
}

func (m Model) renderPalette(matches []slashCmd, width int) string {
	st := m.styles
	innerW := max(16, width-4)
	var lines []string
	for i, c := range matches {
		name := fmt.Sprintf("%-12s", c.Name)
		desc := truncateRunes(c.Desc, max(8, innerW-14))
		row := name + " " + desc
		if i == m.paletteIdx {
			row = st.paletteSel.Width(innerW).Render(row)
		} else {
			row = st.paletteItem.Render(name) + " " + st.paletteDesc.Render(desc)
		}
		lines = append(lines, row)
	}
	return st.paletteBox.Width(max(18, width-2)).Render(strings.Join(lines, "\n"))
}

func (m Model) renderSidebar(h int) string {
	st := m.styles
	th := st.theme
	usedMB, totalMB := parseVRAM(m.vram)
	vramCol := barColor(usedMB, totalMB, th.Accent, th.Amber, th.Red)
	ctxCol := barColor(m.lastPrompt, m.cfg.App.ContextWindow, th.Green, th.Amber, th.Red)
	vramBar := progressBar(usedMB, totalMB, 14, vramCol, st.barTrack, st.barText)
	ctxBar := progressBar(m.lastPrompt, m.cfg.App.ContextWindow, 14, ctxCol, st.barTrack, st.barText)
	tokText := "—"
	if m.lastTokRate > 0 {
		tokText = fmt.Sprintf("%.1f t/s", m.lastTokRate)
	}
	rule := st.sideRule.Render(strings.Repeat("─", 22))
	kv := func(k, v string) string {
		return st.sideKey.Render(fmt.Sprintf("%-6s ", k)) + st.sideVal.Render(v)
	}

	var b []string
	b = append(b, st.sideTitle.Render("Session"))
	b = append(b, rule)
	b = append(b, kv("Mode", m.activeMode()))
	if m.cfg.Pair {
		b = append(b, kv("Think", shortPreview(m.cfg.PairThinkerKey, 15)))
		b = append(b, kv("Build", shortPreview(m.cfg.PairBuilderKey, 15)))
	} else {
		b = append(b, kv("Model", shortPreview(m.cfg.Preset.Key, 15)))
	}
	b = append(b, kv("Speed", tokText))
	b = append(b, kv("RAG", fmt.Sprintf("%d chunks", chunkCount(m.cfg.RagIndex))))
	b = append(b, "")
	b = append(b, st.sideTitle.Render("Local GPU"))
	b = append(b, rule)
	b = append(b, st.sideKey.Render(fmt.Sprintf("VRAM %d/%dM", usedMB, totalMB)))
	b = append(b, vramBar)
	b = append(b, st.sideKey.Render(fmt.Sprintf("CTX  %d/%dk", m.lastPrompt, m.cfg.App.ContextWindow/1024)))
	b = append(b, ctxBar)
	if m.hasCluster {
		s := m.clusterSnap
		dot := func(ok bool) string {
			if ok {
				return st.okDot.Render("●")
			}
			return st.offDot.Render("○")
		}
		peerMs := "off"
		if s.PeerOllamaUp {
			peerMs = fmt.Sprintf("%dms", s.PeerOllamaMs)
		}
		b = append(b, "")
		b = append(b, st.sideTitle.Render("Cluster"))
		b = append(b, rule)
		b = append(b, fmt.Sprintf("%s %s", dot(s.LocalOllamaUp), s.LocalNode))
		b = append(b, fmt.Sprintf("%s %s %s", dot(s.PeerOllamaUp), s.PeerNode, peerMs))
		b = append(b, st.subtle.Render(fmt.Sprintf("br: %s local  %s peer", dot(s.LocalBridgeUp), dot(s.PeerBridgeUp))))
	}
	b = append(b, "")
	b = append(b, st.subtle.Render("ctrl+b close drawer"))

	return st.sidePane.Width(26).Height(h).Render(strings.Join(b, "\n"))
}

func (m Model) renderStatusBar() string {
	st := m.styles
	left := st.dim.Render(m.cwd)
	if m.hasCluster {
		s := m.clusterSnap
		dot := func(ok bool) string {
			if ok {
				return st.okDot.Render("●")
			}
			return st.offDot.Render("○")
		}
		left += "  " + dot(s.LocalOllamaUp) + " " + st.subtle.Render(s.LocalNode) +
			"  " + dot(s.PeerOllamaUp) + " " + st.subtle.Render(s.PeerNode)
	}

	var right string
	switch {
	case m.startingEngine:
		right = st.dim.Render(m.spin.View() + " starting engine")
	case m.busy:
		right = st.dim.Render("esc cancel · streaming")
	default:
		parts := []string{st.theme.Name}
		if m.lastTokRate > 0 {
			parts = append(parts, fmt.Sprintf("%.1f t/s", m.lastTokRate))
		}
		if m.lastPrompt > 0 && m.cfg.App.ContextWindow > 0 {
			pct := (m.lastPrompt * 100) / m.cfg.App.ContextWindow
			parts = append(parts, fmt.Sprintf("%d%% ctx", pct))
		}
		right = st.subtle.Render(strings.Join(parts, " · "))
	}

	w := max(20, m.width)
	inner := max(10, w-4)
	gap := inner - lipgloss.Width(left) - lipgloss.Width(right)
	var line string
	if gap >= 2 {
		line = left + strings.Repeat(" ", gap) + right
	} else {
		line = truncateRunes(right, inner)
	}
	return st.statusBar.Width(w).Render(line)
}

func (m Model) renderHome(colW int) string {
	st := m.styles
	title := st.homeTitle.Render("juthi")
	if colW >= 44 {
		logo := []string{
			"  █  █ █  ▀█▀  █ █  █",
			"  █  █ █   █   █▀█  █",
			"▀▀   ▀▀▀   ▀   ▀ ▀  ▀",
		}
		title = st.homeTitle.Render(strings.Join(logo, "\n"))
	}
	sub := st.homeSub.Render("dual-laptop coding agent")
	composer := m.renderComposer(colW)
	palette := m.activePalette()

	tips := st.subtle.Render("shift+tab") + st.dim.Render(" swap   ") +
		st.subtle.Render("ctrl+p") + st.dim.Render(" pair   ") +
		st.subtle.Render("ctrl+b") + st.dim.Render(" stats   ") +
		st.subtle.Render("ctrl+l") + st.dim.Render(" clear")

	blocks := []string{
		lipgloss.PlaceHorizontal(colW, lipgloss.Center, title),
		lipgloss.PlaceHorizontal(colW, lipgloss.Center, sub),
		"",
		composer,
	}
	if len(palette) > 0 {
		blocks = append(blocks, m.renderPalette(palette, colW))
	} else {
		blocks = append(blocks, lipgloss.PlaceHorizontal(colW, lipgloss.Center, tips))
	}

	content := lipgloss.JoinVertical(lipgloss.Left, blocks...)
	bodyH := max(6, m.height-1)
	var body string
	if m.showSide && m.width >= 104 {
		leftW := max(colW, m.width-27)
		centered := lipgloss.Place(leftW, bodyH, lipgloss.Center, lipgloss.Center, content)
		body = lipgloss.JoinHorizontal(lipgloss.Top, centered, m.renderSidebar(bodyH))
	} else {
		body = lipgloss.Place(max(20, m.width), bodyH, lipgloss.Center, lipgloss.Center, content)
	}
	return lipgloss.JoinVertical(lipgloss.Left, body, m.renderStatusBar())
}

func (m Model) View() string {
	if len(m.history) == 0 && !m.busy && m.pendingConfirm == nil {
		return m.renderHome(m.readingWidth())
	}

	st := m.styles
	colW := m.readingWidth()

	title := m.sessionTitle
	if title == "" {
		title = m.cwd
	}
	leftTop := st.brand.Render("juthi") + st.subtle.Render("  /  "+shortPreview(title, max(12, colW-24)))
	var rightTop string
	if m.startingEngine {
		rightTop = st.dim.Render(m.spin.View() + " starting engine")
	} else if m.busy {
		rightTop = st.dim.Render(m.spin.View() + " streaming")
	} else if !m.vp.AtBottom() {
		rightTop = st.scrollBadge.Render(fmt.Sprintf("%d%%", int(m.vp.ScrollPercent()*100)))
	} else {
		rightTop = st.subtle.Render("ctrl+b stats")
	}
	w := max(20, m.width)
	inner := max(10, w-4)
	gap := inner - lipgloss.Width(leftTop) - lipgloss.Width(rightTop)
	var topLine string
	if gap >= 2 {
		topLine = leftTop + strings.Repeat(" ", gap) + rightTop
	} else {
		topLine = truncateRunes(leftTop, inner)
	}
	topBar := st.topBar.Width(w).Render(topLine)

	vpText := m.vp.View()
	palette := m.activePalette()
	palBlock := ""
	if len(palette) > 0 {
		palBlock = m.renderPalette(palette, colW)
		palH := strings.Count(palBlock, "\n") + 1
		lines := strings.Split(vpText, "\n")
		if len(lines) > palH {
			vpText = strings.Join(lines[palH:], "\n")
		} else {
			vpText = ""
		}
	}

	composer := m.renderComposer(colW)
	chatCol := vpText
	if palBlock != "" {
		if chatCol != "" {
			chatCol += "\n" + palBlock
		} else {
			chatCol = palBlock
		}
	}
	mainCol := lipgloss.JoinVertical(lipgloss.Left, chatCol, composer)

	var body string
	if m.showSide && m.width >= 104 {
		pad := max(1, (m.width-27-colW)/2)
		leftWrap := lipgloss.NewStyle().PaddingLeft(pad).Width(max(colW, m.width-27)).Render(mainCol)
		body = lipgloss.JoinHorizontal(lipgloss.Top, leftWrap, m.renderSidebar(max(6, m.height-2)))
	} else {
		body = lipgloss.PlaceHorizontal(w, lipgloss.Center, mainCol)
	}

	return lipgloss.JoinVertical(lipgloss.Left, topBar, body, m.renderStatusBar())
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

func shortenPath(p string) string {
	home, err := os.UserHomeDir()
	if err == nil && home != "" && strings.HasPrefix(p, home) {
		rel := strings.TrimPrefix(p, home)
		if rel == "" {
			return "~"
		}
		return "~" + rel
	}
	return p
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
		m.appendEntry(historyEntry{kind: "err", text: "no `" + role + "` model configured in " + config.Path()})
		return m, nil
	}
	m.busy = true
	m.phaseText = "switching to " + p.Key
	appCfg := m.cfg.App
	return m, func() tea.Msg {
		ep, err := engine.Start(appCfg, p, nil)
		return engineReadyMsg{preset: p, endpoint: ep, vram: engine.VRAMUsage(), err: err}
	}
}

// autoCompact trims bulky older tool results once prompt usage crosses 75% of CTX.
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
	return fmt.Sprintf("%s ⇄ %s", cfg.PairThinkerKey, cfg.PairBuilderKey)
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

// EffectiveEffort returns an explicit override if non-empty, else the model's
// configured default_think (defaulting to "none").
func EffectiveEffort(p engine.Preset, override string) string {
	if override != "" {
		return NormalizeThink(override, p)
	}
	if strings.TrimSpace(p.DefaultThink) != "" {
		return NormalizeThink(p.DefaultThink, p)
	}
	return "none"
}

// EffectiveMaxTokens respects per-model max_tokens tuning when present.
func EffectiveMaxTokens(p engine.Preset, fallback int) int {
	if p.MaxTokens > 0 {
		return p.MaxTokens
	}
	if fallback > 0 {
		return fallback
	}
	return 4096
}

// EffectiveTemp respects per-model temperature tuning when present.
func EffectiveTemp(p engine.Preset, fallback float64) float64 {
	if p.Temperature != nil {
		return *p.Temperature
	}
	return fallback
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
	ch <- streamEvent{kind: "phase", role: "thinker", label: thinker.Key, text: fmt.Sprintf("Thinker (%s) planning", thinker.Key)}
	thinkSys := "You are the Thinker/Architect paired with a Builder agent that has read_file, write_file, edit_file, bash, search_kb. " +
		"Produce a tight actionable build brief (max 8 short lines): exact goal, files/edits or commands, and one quick verification check. " +
		"Never tell Builder to read bearer token files or use self-matching pkill -f patterns. No fluff."
	if !cfg.UseTools {
		thinkSys = "You are the Thinker paired with a Builder agent (tools disabled). Produce a concise structured plan (max 5 short lines). No fluff."
	}
	thinkMsgs := []map[string]any{
		{"role": "system", "content": thinkSys},
		{"role": "user", "content": promptText},
	}
	planRes, err := client.StreamChat(
		ctx, thinker.Endpoint, thinker.ID, thinker.Harmony,
		thinkMsgs, nil, false, EffectiveEffort(thinker, ""), 450, 0.2,
		client.Callbacks{OnContent: func(t string) { ch <- streamEvent{kind: "tok", text: t} }},
	)
	if err != nil {
		ch <- streamEvent{kind: "note", text: fmt.Sprintf("thinker unavailable (%v) — using builder directly", err)}
		planRes.Content = ""
	} else {
		ch <- streamEvent{
			kind:      "metrics",
			role:      "thinker",
			label:     thinker.Key,
			elapsed:   planRes.Elapsed,
			tokRate:   planRes.TokPerSec,
			promptTok: planRes.PromptTokens,
			outTok:    planRes.OutputTokens,
		}
	}

	buildInput := promptText
	if strings.TrimSpace(planRes.Content) != "" {
		buildInput = fmt.Sprintf(
			"%s\n\n<thinker_plan model=\"%s\">\n%s\n</thinker_plan>\nRules: never read/print bearer token files into context (reference paths in code only); use Authorization: Bearer headers and JSON-RPC POST for MCP; never use self-matching pkill -f. Execute cleanly using tools if needed and verify.",
			promptText, thinker.Key, strings.TrimSpace(planRes.Content),
		)
	}
	workMsgs[len(workMsgs)-1] = map[string]any{"role": "user", "content": buildInput}

	var toolTrace strings.Builder
	finalBuilderReply := ""
	usedTools := false

	for round := 1; round <= maxRounds; round++ {
		phase := fmt.Sprintf("Builder (%s) executing", builder.Key)
		if maxRounds > 1 {
			phase = fmt.Sprintf("Builder (%s) round %d/%d", builder.Key, round, maxRounds)
		}
		ch <- streamEvent{kind: "phase", role: "builder", label: builder.Key, text: phase}
		roundDone := false
		builderEffort := EffectiveEffort(builder, "")
		builderMax := EffectiveMaxTokens(builder, cfg.MaxTokens)
		builderTemp := EffectiveTemp(builder, cfg.Temperature)
		for step := 0; step < 8; step++ {
			res, err := client.StreamChat(
				ctx, builder.Endpoint, builder.ID, builder.Harmony,
				workMsgs, schemas, cfg.UseTools, builderEffort, builderMax, builderTemp,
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
				kind:      "metrics",
				role:      "builder",
				label:     builder.Key,
				elapsed:   res.Elapsed,
				tokRate:   res.TokPerSec,
				promptTok: res.PromptTokens,
				outTok:    res.OutputTokens,
			}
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
				ch <- streamEvent{kind: "tool", toolName: tc.Name, toolArgs: tc.Arguments}
				out := execToolConfirm(ch, cfg, tc)
				ch <- streamEvent{kind: "tool_done", toolName: tc.Name, toolOut: out}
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
		ch <- streamEvent{kind: "phase", role: "review", label: thinker.Key, text: fmt.Sprintf("Thinker (%s) reviewing", thinker.Key)}
		reviewMsgs := []map[string]any{
			{"role": "system", "content": "You are the strict Thinker reviewer. Inspect the ACTUAL tool trace (do not trust claims alone). Reply with `DONE: <1-line confirmation>` ONLY if the tool trace proves every requested file was created/edited AND verified cleanly (no truncation, no failed exit codes). If any requested write_file/edit_file or verification is missing or failed, reply `FIX: <exact tool action to run>`."},
			{"role": "user", "content": fmt.Sprintf("Original request: %s\n\nTool trace:\n%s\n\nBuilder summary:\n%s", userText, shortPreview(toolTrace.String(), 2400), shortPreview(finalBuilderReply, 800))},
		}
		revRes, err := client.StreamChat(
			ctx, thinker.Endpoint, thinker.ID, thinker.Harmony,
			reviewMsgs, nil, false, EffectiveEffort(thinker, ""), 220, 0.1,
			client.Callbacks{},
		)
		if err != nil {
			break
		}
		verdict, detail := ParseReviewVerdict(revRes.Content)
		ch <- streamEvent{
			kind:    "review",
			role:    "review",
			label:   thinker.Key,
			verdict: verdict,
			text:    detail,
			elapsed: revRes.Elapsed,
			tokRate: revRes.TokPerSec,
		}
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
