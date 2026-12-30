package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"juthi/internal/client"
	"juthi/internal/cluster"
	"juthi/internal/config"
	"juthi/internal/engine"
	"juthi/internal/rag"
	"juthi/internal/session"
	"juthi/internal/setup"
	"juthi/internal/tools"
	"juthi/internal/tui"
)

func printHelp() {
	fmt.Println(`juthi — Beginner-friendly Go + Bubble Tea AI CLI for big local models on low VRAM

Start Here (Rookies):
  juthi setup                   Guided wizard (auto-detects GPU, models & KB folders)
  juthi guide                   Plain-English low-VRAM architecture & tuning guide
  juthi                         Open the GUI-style Bubble Tea TUI

Knowledge Base (Zero-VRAM BM25 RAG):
  juthi kb list                 List indexed knowledge-base folders
  juthi kb add <folder>         Add a folder & re-index immediately (<0.5s)
  juthi kb remove <folder>      Remove a folder & re-index
  juthi index [paths...]        Rebuild BM25 index manually
  juthi search "query"          Instant BM25 lookup (<1 ms, 0 VRAM)
  juthi rag-stats               Show index size, chunks, terms, router backup

Chat, Pipe & Sessions:
  juthi "your prompt"           One-shot query (supports piped stdin!)
  cat err.log | juthi "fix?"    Pipe any log/file/diff into a prompt
  juthi -p "your prompt"        One-shot query
  juthi -r [name]               Resume last (or named) saved session in TUI
  juthi sessions                List saved sessions
  juthi cluster                 Live status across both laptops & MCP bridges
  juthi doctor                  Health, latency, Auto-Solo/Pair & RAG diagnostic
  juthi bench [model-key]       Quick live tok/s + JSON tool-call sanity probe
  juthi export-sft [out.jsonl]  Export saved sessions as OpenAI JSONL for LoRA
  juthi update [--win]          Pull (if clean), test, and rebuild juthi (+ optional juthi.exe)
  juthi all "prompt"            Broadcast read-only prompt to all 4 bridge agents
  juthi ask <agent> "prompt"    Query desktop:agy|juthi:agy|juthi:qwen|juthi:opencode
  juthi start [model] | stop | status
  juthi init                    Create starter config.json without wizard

Flags:
  -m, --model <key|id>          Model preset from config.json
  --think off|low|med|high      Reasoning effort override
  --temp <0..2>                 Sampling temperature (default: 0.3)
  --max-tokens N                Max output tokens (default: 4096)
  --system "prompt"             Custom system prompt override
  --rag                         Auto-inject top 3 RAG chunks
  --pair                        Auto Thinker→Builder collaboration on every prompt
  --swap                        Enable pair mode with Thinker & Builder swapped
  --ops                         Include ops_context from config.json
  -f, --file <path>             Attach file into prompt (one-shot or TUI)
  --no-tools                    Disable tool calls
  --show-think                  Show reasoning tokens
  -y, --yes                     Auto-approve bash calls
  --theme <name>                TUI theme: tokyo|ocean|catppuccin|gruvbox|mono
  -r, --resume [name]           Resume saved session (default: last)
  --save <name>                 Save one-shot conversation to session

Config:
  ` + config.Path())
}

func main() {
	app := config.Load()
	preset := engine.DefaultPreset(app)
	thinkOverride := ""
	ops := false
	useRAG := false
	pairMode := app.Cluster.PairMode
	pairThinker := app.Cluster.ThinkerModel
	pairBuilder := app.Cluster.BuilderModel
	swapPair := false
	useTools := true
	showThink := false
	autoYes := false
	maxTokens := 4096
	temperature := 0.3
	systemExtra := ""
	resumeName := ""
	saveName := ""
	attachFile := ""
	themeOverride := ""
	cmd := ""
	prompt := ""
	var extraPaths []string

	args := os.Args[1:]
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "-h", "--help", "help":
			printHelp()
			return
		case "init", "setup", "guide", "kb", "start", "stop", "status", "index", "search", "sessions", "rag-stats", "cluster", "doctor", "bench", "export-sft", "update", "all", "broadcast", "ask":
			if cmd == "" {
				cmd = args[i]
				if (cmd == "start" || cmd == "bench") && i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
					p, ok := engine.ParsePreset(app, args[i+1])
					if !ok {
						fatal("unknown model `%s` (check %s)", args[i+1], config.Path())
					}
					preset = p
					i++
				} else if cmd == "index" || cmd == "kb" || cmd == "ask" || cmd == "update" || cmd == "export-sft" {
					for i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
						i++
						extraPaths = append(extraPaths, args[i])
					}
					if cmd == "update" {
						for i+1 < len(args) {
							i++
							extraPaths = append(extraPaths, args[i])
						}
					}
				} else if cmd == "all" || cmd == "broadcast" {
					if i+1 < len(args) {
						prompt = strings.Join(args[i+1:], " ")
						i = len(args)
					}
				} else if cmd == "search" {
					i++
					if i >= len(args) {
						fatal("search requires a query")
					}
					prompt = args[i]
				}
				continue
			}
			fatal("unexpected argument `%s`", args[i])
		case "-m", "--model":
			i++
			if i >= len(args) {
				fatal("--model requires a model key or id")
			}
			p, ok := engine.ParsePreset(app, args[i])
			if !ok {
				fatal("unknown model `%s` (check %s)", args[i], config.Path())
			}
			preset = p
		case "--think":
			i++
			if i >= len(args) {
				fatal("--think requires a value")
			}
			thinkOverride = args[i]
		case "--temp":
			i++
			if i >= len(args) {
				fatal("--temp requires a number")
			}
			v, err := strconv.ParseFloat(args[i], 64)
			if err != nil || v < 0 || v > 2 {
				fatal("invalid --temp `%s` (0.0..2.0)", args[i])
			}
			temperature = v
		case "--system":
			i++
			if i >= len(args) {
				fatal("--system requires text")
			}
			systemExtra = args[i]
		case "-f", "--file":
			i++
			if i >= len(args) {
				fatal("--file requires a path")
			}
			attachFile = args[i]
		case "-r", "--resume":
			if i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
				i++
				resumeName = args[i]
			} else {
				resumeName = "last"
			}
		case "--save":
			i++
			if i >= len(args) {
				fatal("--save requires a session name")
			}
			saveName = args[i]
		case "-p", "--prompt":
			i++
			if i >= len(args) {
				fatal("-p requires a prompt string")
			}
			prompt = args[i]
		case "--ops":
			ops = true
		case "--rag":
			useRAG = true
		case "--pair":
			pairMode = true
		case "--no-pair":
			pairMode = false
		case "--swap":
			pairMode = true
			swapPair = true
		case "--no-tools":
			useTools = false
		case "--show-think":
			showThink = true
		case "-y", "--yes":
			autoYes = true
		case "--theme":
			i++
			if i >= len(args) {
				fatal("--theme requires a name (%s)", strings.Join(tui.ThemeNames(), "|"))
			}
			themeOverride = args[i]
		case "--max-tokens":
			i++
			if i >= len(args) {
				fatal("--max-tokens requires a number")
			}
			if _, err := fmt.Sscanf(args[i], "%d", &maxTokens); err != nil {
				fatal("invalid --max-tokens `%s`", args[i])
			}
		default:
			if strings.HasPrefix(args[i], "-") {
				fatal("unknown flag `%s` (try --help)", args[i])
			}
			if prompt == "" {
				prompt = args[i]
			} else {
				prompt += " " + args[i]
			}
		}
	}

	switch cmd {
	case "setup":
		if err := setup.RunWizard(app); err != nil {
			fatal("%v", err)
		}
		return
	case "guide":
		setup.PrintGuide(app)
		return
	case "kb":
		handleKB(app, extraPaths)
		return
	case "init":
		cfgPath := config.Path()
		if _, err := os.Stat(cfgPath); err == nil {
			fmt.Printf("Config already exists at %s\n", cfgPath)
			return
		}
		if err := os.MkdirAll(filepath.Dir(cfgPath), 0o755); err != nil {
			fatal("%v", err)
		}
		blob, err := json.MarshalIndent(config.Default(), "", "  ")
		if err != nil {
			fatal("%v", err)
		}
		if err := os.WriteFile(cfgPath, blob, 0o644); err != nil {
			fatal("%v", err)
		}
		fmt.Printf("Created %s\nEdit `blob_path`, `args`, `rag_paths`, and `ops_context` for your machine.\n", cfgPath)
		return
	case "start":
		if _, err := engine.Start(app, preset, func(s string) { fmt.Fprintln(os.Stderr, s) }); err != nil {
			fatal("%v", err)
		}
		return
	case "stop":
		if err := engine.Stop(app); err != nil {
			fatal("%v", err)
		}
		fmt.Printf("Stopped llama-server | VRAM: %s\n", engine.VRAMUsage())
		return
	case "status":
		ep, err := engine.Endpoint(app)
		if err != nil {
			fmt.Printf("engine:   error (%v)\nvram:     %s\n", err, engine.VRAMUsage())
			return
		}
		state := "stopped"
		if engine.IsHealthy(ep) {
			state = "running"
		}
		model := engine.ActiveModel(app)
		if model == "" {
			model = "none"
		}
		fmt.Printf("engine:   %s\nmodel:    %s\nvram:     %s\nendpoint: %s/v1\nconfig:   %s\n", state, model, engine.VRAMUsage(), ep, config.Path())
		return
	case "cluster":
		s := cluster.Probe(app)
		fmt.Printf("local (%s):\n  engine: %v (%d ms) active=%s models=%v\n  bridge: %v\n",
			s.LocalNode, s.LocalOllamaUp, s.LocalOllamaMs, emptyDash(s.LocalActiveModel), s.LocalModels, s.LocalBridgeUp)
		fmt.Printf("peer (%s):\n  engine: %v (%d ms) active=%s models=%v\n  bridge: %v\n",
			s.PeerNode, s.PeerOllamaUp, s.PeerOllamaMs, emptyDash(s.PeerActiveModel), s.PeerModels, s.PeerBridgeUp)
		return
	case "doctor":
		handleDoctor(app)
		return
	case "bench":
		handleBench(app, preset)
		return
	case "export-sft":
		outPath := "juthi_sft_dataset.jsonl"
		if len(extraPaths) > 0 {
			outPath = extraPaths[0]
		}
		handleExportSFT(outPath)
		return
	case "update":
		handleUpdate(extraPaths)
		return
	case "all", "broadcast":
		if prompt == "" {
			fatal("usage: juthi all <prompt>")
		}
		replies := cluster.Broadcast(context.Background(), app, cluster.DefaultTargets(), prompt, "plan")
		for _, r := range replies {
			st := "OK"
			if !r.OK {
				st = "ERR"
			}
			fmt.Printf("\n=== %s (%s · %.1fs) ===\n%s\n", r.Target, st, r.Elapsed.Seconds(), r.Text)
		}
		return
	case "ask":
		if len(extraPaths) < 2 {
			fatal("usage: juthi ask <desktop:agy|juthi:agy|juthi:qwen|juthi:opencode> <prompt>")
		}
		target := extraPaths[0]
		q := strings.Join(extraPaths[1:], " ")
		rep := cluster.AskOne(context.Background(), app, target, q, "plan")
		fmt.Printf("[%s | ok=%v | %.1fs]\n%s\n", rep.Target, rep.OK, rep.Elapsed.Seconds(), rep.Text)
		return
	case "sessions":
		list, err := session.List()
		if err != nil {
			fatal("%v", err)
		}
		if len(list) == 0 {
			fmt.Println("No saved sessions yet. Use `/save <name>` in the TUI or `--save <name>`.")
			return
		}
		for _, s := range list {
			fmt.Printf("%-18s | %-15s | %3d msgs | %s\n", s.Name, s.Model, len(s.Messages), s.UpdatedAt)
		}
		return
	case "rag-stats":
		p := rag.IndexPath()
		fi, err := os.Stat(p)
		if err != nil {
			fatal("RAG index not found (run `juthi index`)")
		}
		idx, err := rag.Load()
		if err != nil {
			fatal("%v", err)
		}
		router := "none"
		for _, ch := range idx.Chunks {
			if strings.HasPrefix(ch.Source, "router:") {
				parts := strings.SplitN(ch.Source, ":", 3)
				if len(parts) >= 2 {
					router = parts[1]
				}
				break
			}
		}
		fmt.Printf("index:   %s (%.2f MB)\nfiles:   %d\nchunks:  %d\nterms:   %d\nrouter:  %s\n",
			p, float64(fi.Size())/(1024*1024), idx.FileCount, len(idx.Chunks), len(idx.DF), router)
		return
	case "index":
		useDefaults := len(extraPaths) == 0
		paths := extraPaths
		routerDir := ""
		if useDefaults {
			paths = rag.DefaultPaths(app)
			routerDir = app.RouterBackupDir
		}
		t0 := time.Now()
		idx, err := rag.Build(paths, routerDir)
		if err != nil {
			fatal("%v", err)
		}
		fmt.Printf("Indexed %d files -> %d chunks (%d terms) in %.2fs -> %s\n",
			idx.FileCount, len(idx.Chunks), len(idx.DF), time.Since(t0).Seconds(), rag.IndexPath())
		return
	case "search":
		idx, err := rag.Load()
		if err != nil {
			fatal("%v", err)
		}
		t0 := time.Now()
		hits := idx.Search(prompt, 5)
		fmt.Print(rag.FormatHits(hits))
		fmt.Fprintf(os.Stderr, "[%d hits in %.2f ms across %d chunks]\n",
			len(hits), float64(time.Since(t0).Microseconds())/1000.0, len(idx.Chunks))
		return
	}

	pipedData := ""
	if fi, err := os.Stdin.Stat(); err == nil && (fi.Mode()&os.ModeCharDevice) == 0 {
		raw, err := io.ReadAll(io.LimitReader(os.Stdin, 24*1024))
		if err == nil {
			pipedData = strings.TrimSpace(string(raw))
		}
	}

	fileBlock := ""
	if attachFile != "" {
		raw, err := os.ReadFile(attachFile)
		if err != nil {
			fatal("failed to read --file %s: %v", attachFile, err)
		}
		body := string(raw)
		if len(body) > 12000 {
			body = body[:12000] + "\n[truncated to 12 KB]"
		}
		fileBlock = fmt.Sprintf("<file path=\"%s\">\n%s\n</file>\n\n", attachFile, body)
	}

	think := preset.DefaultThink
	if thinkOverride != "" {
		think = tui.NormalizeThink(thinkOverride, preset)
	}

	isOneShot := prompt != "" || pipedData != ""
	var ragIdx *rag.Index
	ep := ""
	if isOneShot {
		if useRAG {
			ragIdx, _ = rag.Load()
			if ragIdx == nil {
				fmt.Fprintln(os.Stderr, "[rag] index missing — run `juthi index` first")
			}
		}
		var err error
		ep, err = engine.Start(app, preset, func(s string) { fmt.Fprintln(os.Stderr, s) })
		if err != nil {
			fatal("%v", err)
		}
	}

	if swapPair {
		pairThinker, pairBuilder = pairBuilder, pairThinker
	}
	cfg := tui.Config{
		App:            app,
		Preset:         preset,
		Think:          think,
		Ops:            ops,
		RAG:            useRAG,
		Pair:           pairMode,
		PairThinkerKey: pairThinker,
		PairBuilderKey: pairBuilder,
		PairMaxRounds:  app.Cluster.PairMaxRounds,
		UseTools:       useTools,
		ShowThinking:   showThink,
		AutoYes:        autoYes,
		MaxTokens:      maxTokens,
		Temperature:    temperature,
		SystemExtra:    systemExtra,
		ResumeName:     resumeName,
		Endpoint:       ep,
		Theme:          themeOverride,
		LoadRAGOnStart: useRAG && !isOneShot,
		RagIndex:       ragIdx,
	}

	if isOneShot {
		combined := fileBlock + prompt
		if pipedData != "" {
			if prompt != "" {
				combined = fmt.Sprintf("%s<stdin>\n%s\n</stdin>\n\n%s", fileBlock, pipedData, prompt)
			} else {
				combined = fileBlock + pipedData
			}
		}
		runOneShot(cfg, combined, saveName)
		return
	}

	p := tea.NewProgram(tui.New(cfg), tea.WithAltScreen(), tea.WithMouseCellMotion())
	if _, err := p.Run(); err != nil {
		fatal("tui error: %v", err)
	}
}

func runOneShot(cfg tui.Config, prompt string, saveName string) {
	msgs := []map[string]any{{"role": "system", "content": tui.BuildSystem(cfg)}}
	userText := prompt
	if cfg.RAG && cfg.RagIndex != nil {
		hits := cfg.RagIndex.Search(prompt, 3)
		if len(hits) > 0 {
			var src []string
			for _, h := range hits {
				src = append(src, fmt.Sprintf("%s (L%d-%d)", h.Chunk.Source, h.Chunk.StartLine, h.Chunk.EndLine))
			}
			fmt.Fprintf(os.Stderr, "[rag] %s\n", strings.Join(src, " | "))
			ctxText := rag.FormatHits(hits)
			if len(ctxText) > 3600 {
				ctxText = ctxText[:3600]
			}
			userText = fmt.Sprintf("<kb_context>\n%s\n</kb_context>\n\n%s", ctxText, prompt)
		}
	}
	msgs = append(msgs, map[string]any{"role": "user", "content": userText})
	schemas := tools.Schemas()
	reader := bufio.NewReader(os.Stdin)

	// One-shot Thinker→Builder→Review pair collaboration when --pair / pair_mode is active
	var pairThinker engine.Preset
	pairActive := false
	maxRounds := 1
	planText := ""
	if cfg.Pair {
		tp, ok1 := engine.ParsePreset(cfg.App, cfg.PairThinkerKey)
		bp, ok2 := engine.ParsePreset(cfg.App, cfg.PairBuilderKey)
		if ok1 && ok2 && tp.Endpoint != "" && bp.Endpoint != "" && tp.Key != bp.Key {
			tEP, tOK, _, _ := engine.ResolveEndpoint(tp)
			bEP, bOK, _, _ := engine.ResolveEndpoint(bp)
			if tOK && bOK {
				tp.Endpoint = tEP
				bp.Endpoint = bEP
				pairThinker = tp
				pairActive = true
				maxRounds = cfg.PairMaxRounds
				if maxRounds <= 0 {
					maxRounds = 2
				}
				thinkSys := "You are the Thinker/Architect paired with a Builder agent that has read_file, write_file, edit_file, bash, search_kb. Emit a tight actionable build brief (max 8 lines): goal, files/commands, and verification check. Never tell Builder to read bearer token files or use self-matching pkill -f patterns."
				if !cfg.UseTools {
					thinkSys = "You are the Thinker paired with a Builder agent (tools disabled). Produce a concise structured plan (max 5 short lines). No fluff."
				}
				fmt.Fprintf(os.Stderr, "\x1b[35m[thinker: %s (%s)]\x1b[0m\n", tp.Key, tp.ID)
				thinkRes, err := client.StreamChat(
					context.Background(), tp.Endpoint, tp.ID, tp.Harmony,
					[]map[string]any{
						{"role": "system", "content": thinkSys},
						{"role": "user", "content": userText},
					},
					nil, false, tui.EffectiveEffort(tp, ""), 450, 0.2,
					client.Callbacks{OnContent: func(t string) { fmt.Print(t) }},
				)
				fmt.Println()
				if err != nil {
					fmt.Fprintf(os.Stderr, "\x1b[33m[thinker unavailable: %v — running builder directly]\x1b[0m\n", err)
				} else {
					planText = strings.TrimSpace(thinkRes.Content)
					fmt.Fprintf(os.Stderr, "\x1b[2m[thinker %.2fs | %.1f tok/s]\x1b[0m\n\x1b[36m[builder: %s (%s)]\x1b[0m\n",
						thinkRes.Elapsed.Seconds(), thinkRes.TokPerSec, bp.Key, bp.ID)
					msgs[len(msgs)-1] = map[string]any{
						"role":    "user",
						"content": fmt.Sprintf("%s\n\n<thinker_plan model=\"%s\">\n%s\n</thinker_plan>\nRules: never read/print bearer token files into context (reference paths in code only); use Authorization: Bearer headers and JSON-RPC POST for MCP; never use self-matching pkill -f. Execute cleanly using tools if needed and verify.", userText, tp.Key, planText),
					}
				}
				cfg.Endpoint = bp.Endpoint
				cfg.Preset = bp
				cfg.Think = tui.EffectiveEffort(bp, "")
				cfg.MaxTokens = tui.EffectiveMaxTokens(bp, cfg.MaxTokens)
				cfg.Temperature = tui.EffectiveTemp(bp, cfg.Temperature)
			} else if bOK {
				fmt.Fprintf(os.Stderr, "\x1b[33m[auto-solo: thinker (%s) offline → running %s solo]\x1b[0m\n", tp.Key, bp.Key)
				cfg.Endpoint = bEP
				cfg.Preset = bp
				cfg.Think = tui.EffectiveEffort(bp, "")
				cfg.MaxTokens = tui.EffectiveMaxTokens(bp, cfg.MaxTokens)
				cfg.Temperature = tui.EffectiveTemp(bp, cfg.Temperature)
			} else if tOK {
				fmt.Fprintf(os.Stderr, "\x1b[33m[auto-solo: builder (%s) offline → running %s solo]\x1b[0m\n", bp.Key, tp.Key)
				cfg.Endpoint = tEP
				cfg.Preset = tp
				cfg.Think = tui.EffectiveEffort(tp, "")
				cfg.MaxTokens = tui.EffectiveMaxTokens(tp, cfg.MaxTokens)
				cfg.Temperature = tui.EffectiveTemp(tp, cfg.Temperature)
			} else {
				fatal("both thinker (%s) and builder (%s) are unreachable — run `juthi doctor`", tp.Key, bp.Key)
			}
		}
	}

	var toolTrace strings.Builder
	usedTools := false
	finalReply := ""

	for round := 1; round <= maxRounds; round++ {
		if pairActive && maxRounds > 1 {
			fmt.Fprintf(os.Stderr, "\x1b[2m[builder round %d/%d]\x1b[0m\n", round, maxRounds)
		}
		roundDone := false
		for step := 0; step < 12; step++ {
			inThink := false
			printed := false
			res, err := client.StreamChat(
				context.Background(),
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
					OnReasoning: func(t string) {
						if cfg.ShowThinking {
							if !inThink {
								fmt.Print("\x1b[2m[think] ")
								inThink = true
							}
							fmt.Print(t)
						}
					},
					OnContent: func(t string) {
						if inThink {
							fmt.Print("\x1b[0m\n")
							inThink = false
						}
						fmt.Print(t)
						printed = true
					},
				},
			)
			if inThink {
				fmt.Print("\x1b[0m\n")
			} else if printed {
				fmt.Println()
			}
			if err != nil {
				fatal("%v", err)
			}
			fmt.Fprintf(os.Stderr, "\x1b[2m[%.2fs | %.1f tok/s | in=%d out=%d]\x1b[0m\n",
				res.Elapsed.Seconds(), res.TokPerSec, res.PromptTokens, res.OutputTokens)
			if len(res.ToolCalls) == 0 {
				finalReply = res.Content
				msgs = append(msgs, map[string]any{"role": "assistant", "content": res.Content})
				roundDone = true
				break
			}
			usedTools = true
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
				var cVal any = res.Content
				if res.Content == "" {
					cVal = nil
				}
				msgs = append(msgs, map[string]any{"role": "assistant", "content": cVal, "tool_calls": tcJSON})
			}
			for _, tc := range res.ToolCalls {
				fmt.Fprintf(os.Stderr, "\x1b[36m→ %s(%s)\x1b[0m\n", tc.Name, tc.Arguments)
				out := ""
				if tc.Name == "bash" && !cfg.AutoYes {
					var parsed struct {
						Command string `json:"command"`
					}
					_ = json.Unmarshal([]byte(tc.Arguments), &parsed)
					fmt.Fprintf(os.Stderr, "\x1b[33mrun bash: `%s`? [y/N] \x1b[0m", parsed.Command)
					ans, _ := reader.ReadString('\n')
					ans = strings.ToLower(strings.TrimSpace(ans))
					if ans != "y" && ans != "yes" {
						out = "cancelled by user"
					} else {
						out = tools.Execute(tc.Name, tc.Arguments, cfg.RagIndex)
					}
				} else {
					out = tools.Execute(tc.Name, tc.Arguments, cfg.RagIndex)
				}
				fmt.Fprintf(&toolTrace, "%s(%s) => %s\n", tc.Name, tc.Arguments, out)
				if cfg.Preset.Harmony {
					msgs = append(msgs, map[string]any{
						"role":    "user",
						"content": fmt.Sprintf("<tool_result name=\"%s\">\n%s\n</tool_result>", tc.Name, out),
					})
				} else {
					msgs = append(msgs, map[string]any{"role": "tool", "tool_call_id": tc.ID, "content": out})
				}
			}
		}
		if !roundDone || !pairActive || !usedTools || round >= maxRounds || planText == "" {
			break
		}
		fmt.Fprintf(os.Stderr, "\x1b[35m[review: %s (%s)]\x1b[0m\n", pairThinker.Key, pairThinker.ID)
		trace := toolTrace.String()
		if len(trace) > 2400 {
			trace = trace[:2400]
		}
		replyPreview := finalReply
		if len(replyPreview) > 800 {
			replyPreview = replyPreview[:800]
		}
		revRes, err := client.StreamChat(
			context.Background(), pairThinker.Endpoint, pairThinker.ID, pairThinker.Harmony,
			[]map[string]any{
				{"role": "system", "content": "You are the strict Thinker reviewer. Inspect the ACTUAL tool trace (do not trust claims alone). Reply with `DONE: <1-line confirmation>` ONLY if the tool trace proves every requested file was created/edited AND verified cleanly (no truncation, no failed exit codes). If any requested write_file/edit_file or verification is missing or failed, reply `FIX: <exact tool action to run>`."},
				{"role": "user", "content": fmt.Sprintf("Original request: %s\n\nTool trace:\n%s\n\nBuilder summary:\n%s", prompt, trace, replyPreview)},
			},
			nil, false, tui.EffectiveEffort(pairThinker, ""), 220, 0.1,
			client.Callbacks{OnContent: func(t string) { fmt.Print(t) }},
		)
		fmt.Println()
		if err != nil {
			fmt.Fprintf(os.Stderr, "\x1b[33m[review unavailable: %v]\x1b[0m\n", err)
			break
		}
		fmt.Fprintf(os.Stderr, "\x1b[2m[review %.2fs | %.1f tok/s]\x1b[0m\n", revRes.Elapsed.Seconds(), revRes.TokPerSec)
		verdict, detail := tui.ParseReviewVerdict(revRes.Content)
		if verdict != "fix" || detail == "" {
			break
		}
		msgs = append(msgs, map[string]any{
			"role":    "user",
			"content": fmt.Sprintf("<thinker_fix>\n%s\n</thinker_fix>\nApply this targeted fix now and verify.", detail),
		})
	}
	targetSave := saveName
	if targetSave == "" {
		targetSave = "last"
	}
	if p, err := session.Save(targetSave, cfg.Preset.ID, msgs); err == nil && saveName != "" {
		fmt.Fprintf(os.Stderr, "\x1b[2m[saved session -> %s]\x1b[0m\n", p)
	}
}

func handleKB(app config.Config, args []string) {
	sub := "list"
	if len(args) > 0 {
		sub = args[0]
	}
	abs := func(p string) string {
		if strings.HasPrefix(p, "~") {
			if home, err := os.UserHomeDir(); err == nil {
				p = filepath.Join(home, strings.TrimPrefix(p, "~"))
			}
		}
		if a, err := filepath.Abs(p); err == nil {
			return a
		}
		return p
	}
	switch sub {
	case "list", "ls":
		fmt.Printf("Config: %s\n", config.Path())
		if len(app.RagPaths) == 0 {
			fmt.Println("No knowledge-base folders configured yet. Run: juthi kb add <folder>")
			return
		}
		for _, p := range app.RagPaths {
			fmt.Printf("  - %s\n", p)
		}
		if app.RouterBackupDir != "" {
			fmt.Printf("  - %s (latest OpenWrt /etc/config/* only)\n", app.RouterBackupDir)
		}
	case "add":
		if len(args) < 2 {
			fatal("usage: juthi kb add <folder>")
		}
		target := abs(args[1])
		if _, err := os.Stat(target); err != nil {
			fatal("path not found: %s", target)
		}
		for _, existing := range app.RagPaths {
			if abs(existing) == target {
				fmt.Printf("Already in KB: %s\n", target)
				return
			}
		}
		app.RagPaths = append(app.RagPaths, target)
		if err := config.Save(app); err != nil {
			fatal("%v", err)
		}
		fmt.Printf("Added %s -> rebuilding RAG index...\n", target)
		t0 := time.Now()
		idx, err := rag.Build(rag.DefaultPaths(app), app.RouterBackupDir)
		if err != nil {
			fatal("%v", err)
		}
		fmt.Printf("Indexed %d files -> %d chunks in %.2fs\n", idx.FileCount, len(idx.Chunks), time.Since(t0).Seconds())
	case "remove", "rm":
		if len(args) < 2 {
			fatal("usage: juthi kb remove <folder>")
		}
		target := abs(args[1])
		var kept []string
		removed := false
		for _, existing := range app.RagPaths {
			if abs(existing) == target {
				removed = true
				continue
			}
			kept = append(kept, existing)
		}
		if !removed {
			fatal("not found in KB: %s", target)
		}
		app.RagPaths = kept
		if err := config.Save(app); err != nil {
			fatal("%v", err)
		}
		fmt.Printf("Removed %s -> rebuilding RAG index...\n", target)
		idx, err := rag.Build(rag.DefaultPaths(app), app.RouterBackupDir)
		if err != nil {
			fatal("%v", err)
		}
		fmt.Printf("Indexed %d files -> %d chunks\n", idx.FileCount, len(idx.Chunks))
	default:
		fatal("usage: juthi kb [list|add <folder>|remove <folder>]")
	}
}

func handleUpdate(args []string) {
	buildWin := false
	for _, a := range args {
		if a == "--win" || a == "win" {
			buildWin = true
		}
	}
	if runtime.GOOS == "windows" {
		fmt.Println("Windows update: pull the latest built juthi.exe from your juthi repo/release into C:\\Users\\juthi\\bin\\juthi.exe (run `juthi update --win` on Linux to cross-build it).")
		return
	}
	repoDir := os.Getenv("JUTHI_REPO_DIR")
	if repoDir == "" {
		home, _ := os.UserHomeDir()
		repoDir = filepath.Join(home, "projects", "juthi")
	}
	if _, err := os.Stat(filepath.Join(repoDir, "go.mod")); err != nil {
		fatal("juthi repo not found at %s (set JUTHI_REPO_DIR)", repoDir)
	}
	run := func(name string, env []string, cmdArgs ...string) error {
		c := exec.Command(name, cmdArgs...)
		c.Dir = repoDir
		c.Stdout = os.Stdout
		c.Stderr = os.Stderr
		if len(env) > 0 {
			c.Env = append(os.Environ(), env...)
		}
		return c.Run()
	}
	if _, err := exec.LookPath("git"); err == nil {
		statusOut, _ := exec.Command("git", "-C", repoDir, "status", "--porcelain").Output()
		if len(strings.TrimSpace(string(statusOut))) == 0 {
			fmt.Println("→ git pull --ff-only")
			if err := run("git", nil, "pull", "--ff-only"); err != nil {
				fatal("git pull failed: %v", err)
			}
		} else {
			fmt.Println("→ repo has local edits; skipping git pull and rebuilding from working tree")
		}
	}
	fmt.Println("→ go test ./...")
	if err := run("go", nil, "test", "./...", "-count=1"); err != nil {
		fatal("tests failed: %v", err)
	}
	exe, err := os.Executable()
	if err != nil {
		home, _ := os.UserHomeDir()
		exe = filepath.Join(home, ".local", "bin", "juthi")
	}
	tmp := exe + ".new"
	fmt.Printf("→ building %s\n", exe)
	if err := run("go", nil, "build", "-ldflags=-s -w", "-o", tmp, "./cmd/juthi"); err != nil {
		fatal("build failed: %v", err)
	}
	if err := os.Rename(tmp, exe); err != nil {
		_ = os.Remove(tmp)
		fatal("install failed: %v", err)
	}
	if buildWin {
		_ = os.MkdirAll(filepath.Join(repoDir, "dist"), 0o755)
		winOut := filepath.Join(repoDir, "dist", "juthi.exe")
		fmt.Printf("→ cross-building %s\n", winOut)
		if err := run("go", []string{"GOOS=windows", "GOARCH=amd64"}, "build", "-ldflags=-s -w", "-o", winOut, "./cmd/juthi"); err != nil {
			fatal("windows build failed: %v", err)
		}
	}
	fmt.Println("✓ juthi updated cleanly")
}

func handleDoctor(app config.Config) {
	fmt.Printf("juthi doctor · node=%s · config=%s\n\n", emptyDash(app.Cluster.NodeName), config.Path())
	fmt.Println("Models:")
	onlineByKey := map[string]string{}
	for _, m := range app.Models {
		p := engine.FromConfig(m)
		ep, ok, ms, active := engine.ResolveEndpoint(p)
		status := "OFFLINE"
		if ok {
			status = fmt.Sprintf("ONLINE (%dms)", ms)
			onlineByKey[m.Key] = ep
		}
		fb := ""
		if len(m.FallbackEndpoints) > 0 {
			fb = fmt.Sprintf(" fallbacks=%d", len(m.FallbackEndpoints))
		}
		fmt.Printf("  [%-13s] %-18s %-26s think=%-4s ep=%s%s active=%s\n",
			status, m.Key, m.ID, emptyDash(m.DefaultThink), ep, fb, emptyDash(active))
	}

	fmt.Println("\nCollaboration Mode:")
	tk, bk := app.Cluster.ThinkerModel, app.Cluster.BuilderModel
	_, tUp := onlineByKey[tk]
	_, bUp := onlineByKey[bk]
	switch {
	case app.Cluster.PairMode && tUp && bUp:
		fmt.Printf("  DUAL PAIR READY: Thinker=%s ⇄ Builder=%s\n", tk, bk)
	case app.Cluster.PairMode && bUp:
		fmt.Printf("  AUTO-SOLO: Thinker=%s offline → runs %s solo (auto-upgrades when online)\n", tk, bk)
	case app.Cluster.PairMode && tUp:
		fmt.Printf("  AUTO-SOLO: Builder=%s offline → runs %s solo (auto-upgrades when online)\n", bk, tk)
	case app.Cluster.PairMode:
		fmt.Printf("  OFFLINE: Neither %s nor %s reachable\n", tk, bk)
	default:
		fmt.Printf("  SOLO (pair_mode=false): default=%s\n", app.DefaultModel)
	}

	fmt.Println("\nMCP Bridges:")
	s := cluster.Probe(app)
	fmt.Printf("  local (%s):  bridge=%v\n", s.LocalNode, s.LocalBridgeUp)
	fmt.Printf("  peer  (%s):  bridge=%v\n", s.PeerNode, s.PeerBridgeUp)

	fmt.Println("\nRAG Index:")
	p := rag.IndexPath()
	if fi, err := os.Stat(p); err != nil {
		fmt.Printf("  MISSING (%s) — run `juthi index`\n", p)
	} else if idx, err := rag.Load(); err != nil {
		fmt.Printf("  ERROR (%v)\n", err)
	} else {
		fmt.Printf("  OK · %d files -> %d chunks (%d terms) · %.2f MB · %s\n",
			idx.FileCount, len(idx.Chunks), len(idx.DF), float64(fi.Size())/(1024*1024), fi.ModTime().Format("2006-01-02 15:04"))
	}
}

func handleBench(app config.Config, preset engine.Preset) {
	ep, ok, ms, _ := engine.ResolveEndpoint(preset)
	if !ok {
		fatal("model `%s` unreachable at %s", preset.Key, ep)
	}
	effort := tui.EffectiveEffort(preset, "")
	fmt.Printf("Benchmarking %s (%s) @ %s (%dms ping, think=%s)...\n", preset.Key, preset.ID, ep, ms, effort)
	res, err := client.StreamChat(
		context.Background(), ep, preset.ID, preset.Harmony,
		[]map[string]any{{"role": "user", "content": `Return ONLY valid JSON: {"ok":true,"node":"juthi","n":3}`}},
		nil, false, effort, 128, 0.0, client.Callbacks{},
	)
	if err != nil {
		fatal("bench text failed: %v", err)
	}
	var obj map[string]any
	jsonOK := json.Unmarshal([]byte(strings.TrimSpace(res.Content)), &obj) == nil && obj["ok"] == true
	fmt.Printf("  json_strict: pass=%v | %.2fs | %.1f tok/s | in=%d out=%d | reply=%q\n",
		jsonOK, res.Elapsed.Seconds(), res.TokPerSec, res.PromptTokens, res.OutputTokens, strings.TrimSpace(res.Content))

	tcRes, err := client.StreamChat(
		context.Background(), ep, preset.ID, preset.Harmony,
		[]map[string]any{{"role": "user", "content": "Call read_file on /tmp/demo.txt lines 1 to 10."}},
		tools.Schemas(), true, effort, 256, 0.0, client.Callbacks{},
	)
	if err != nil {
		fatal("bench tool failed: %v", err)
	}
	tcOK := len(tcRes.ToolCalls) > 0 && tcRes.ToolCalls[0].Name == "read_file"
	detail := tcRes.Content
	if len(tcRes.ToolCalls) > 0 {
		detail = fmt.Sprintf("%s(%s)", tcRes.ToolCalls[0].Name, tcRes.ToolCalls[0].Arguments)
	}
	fmt.Printf("  tool_call:   pass=%v | %.2fs | %.1f tok/s | %s\n",
		tcOK, tcRes.Elapsed.Seconds(), tcRes.TokPerSec, detail)
}

func handleExportSFT(outPath string) {
	list, err := session.List()
	if err != nil {
		fatal("%v", err)
	}
	var out strings.Builder
	kept := 0
	for _, s := range list {
		if len(s.Messages) < 2 {
			continue
		}
		var clean []map[string]any
		for _, m := range s.Messages {
			role, _ := m["role"].(string)
			content, _ := m["content"].(string)
			if (role == "system" || role == "user" || role == "assistant") && strings.TrimSpace(content) != "" {
				clean = append(clean, map[string]any{"role": role, "content": content})
			}
		}
		if len(clean) < 2 {
			continue
		}
		b, err := json.Marshal(map[string]any{"messages": clean, "model": s.Model, "session": s.Name})
		if err != nil {
			continue
		}
		out.Write(b)
		out.WriteByte('\n')
		kept++
	}
	if err := os.WriteFile(outPath, []byte(out.String()), 0o644); err != nil {
		fatal("%v", err)
	}
	fmt.Printf("Exported %d sessions -> %s (ready for QLoRA/SFT curation)\n", kept, outPath)
}

func emptyDash(s string) string {
	if s == "" {
		return "none"
	}
	return s
}

func fatal(format string, a ...any) {
	fmt.Fprintf(os.Stderr, "\x1b[31merror:\x1b[0m "+format+"\n", a...)
	os.Exit(1)
}
