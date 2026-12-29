package tui

import (
	"encoding/json"
	"fmt"
	"strings"
)

type slashCmd struct {
	Name      string
	Desc      string
	NeedsArgs bool
}

var slashCommands = []slashCmd{
	{Name: "/pair", Desc: "toggle pair mode or set /pair <thinker> <builder>"},
	{Name: "/swap", Desc: "flip Thinker and Builder"},
	{Name: "/model", Desc: "switch active model", NeedsArgs: true},
	{Name: "/plan", Desc: "one-shot Thinker plan", NeedsArgs: true},
	{Name: "/all", Desc: "ask all agents on both laptops", NeedsArgs: true},
	{Name: "/ask", Desc: "ask one bridge agent", NeedsArgs: true},
	{Name: "/cluster", Desc: "probe both laptops"},
	{Name: "/thinker", Desc: "switch to Thinker model"},
	{Name: "/builder", Desc: "switch to Builder model"},
	{Name: "/moe", Desc: "switch to MoE model"},
	{Name: "/panel", Desc: "toggle live stats drawer (ctrl+b)"},
	{Name: "/think", Desc: "set thinking off|low|med|high", NeedsArgs: true},
	{Name: "/rag", Desc: "toggle local KB auto-inject (ctrl+r)"},
	{Name: "/ops", Desc: "toggle host ops context (ctrl+o)"},
	{Name: "/tools", Desc: "toggle tool calls"},
	{Name: "/show-think", Desc: "show/hide model reasoning"},
	{Name: "/yes", Desc: "toggle auto-approve bash"},
	{Name: "/add", Desc: "attach a file to context", NeedsArgs: true},
	{Name: "/cd", Desc: "change working directory", NeedsArgs: true},
	{Name: "/search", Desc: "search local knowledge base", NeedsArgs: true},
	{Name: "/index", Desc: "rebuild local KB index"},
	{Name: "/theme", Desc: "switch theme (tokyo|ocean|catppuccin|gruvbox|mono)", NeedsArgs: true},
	{Name: "/save", Desc: "save session"},
	{Name: "/load", Desc: "load saved session", NeedsArgs: true},
	{Name: "/sessions", Desc: "list saved sessions"},
	{Name: "/export", Desc: "export chat to markdown", NeedsArgs: true},
	{Name: "/copy", Desc: "copy last reply"},
	{Name: "/compact", Desc: "trim older messages"},
	{Name: "/clear", Desc: "new empty chat (ctrl+l)"},
	{Name: "/temp", Desc: "set temperature 0..2", NeedsArgs: true},
	{Name: "/max-tokens", Desc: "set max output tokens", NeedsArgs: true},
	{Name: "/guide", Desc: "low-VRAM tuning tips"},
	{Name: "/status", Desc: "print engine status"},
	{Name: "/stop", Desc: "stop local engine and quit"},
	{Name: "/help", Desc: "show all commands & keys"},
	{Name: "/quit", Desc: "exit juthi"},
}

// filterCommands returns matching slash commands when input starts with "/"
// and has no spaces yet (still completing the command name).
func filterCommands(input string) []slashCmd {
	if !strings.HasPrefix(input, "/") || strings.ContainsAny(input, " \n\t") {
		return nil
	}
	q := strings.ToLower(strings.TrimPrefix(input, "/"))
	var prefix, contains []slashCmd
	for _, c := range slashCommands {
		name := strings.ToLower(strings.TrimPrefix(c.Name, "/"))
		if q == "" || strings.HasPrefix(name, q) {
			prefix = append(prefix, c)
		} else if strings.Contains(name, q) || strings.Contains(strings.ToLower(c.Desc), q) {
			contains = append(contains, c)
		}
	}
	out := append(prefix, contains...)
	if len(out) > 8 {
		out = out[:8]
	}
	return out
}

// formatToolCall formats tool calls into concise OpenCode-style one-liners
// instead of dumping raw JSON into the conversation stream.
func formatToolCall(name, argsJSON string) string {
	var m map[string]any
	_ = json.Unmarshal([]byte(argsJSON), &m)
	str := func(k string) string {
		if v, ok := m[k].(string); ok {
			return v
		}
		return ""
	}
	num := func(k string) int {
		if v, ok := m[k].(float64); ok {
			return int(v)
		}
		return 0
	}
	switch name {
	case "read_file":
		p := str("path")
		s, e := num("start_line"), num("end_line")
		if s > 0 && e > 0 {
			return fmt.Sprintf("← read   %s:%d-%d", p, s, e)
		}
		return "← read   " + p
	case "write_file":
		p := str("path")
		c := str("content")
		return fmt.Sprintf("+ write  %s (%d B)", p, len(c))
	case "edit_file":
		return "~ edit   " + str("path")
	case "bash":
		return "$ bash   " + shortPreview(str("command"), 72)
	case "search_kb":
		return fmt.Sprintf("? search %q", shortPreview(str("query"), 56))
	default:
		return "→ " + name + " " + shortPreview(argsJSON, 64)
	}
}

func formatToolResult(out string) string {
	flat := strings.TrimSpace(out)
	if flat == "" {
		return ""
	}
	lines := strings.Split(flat, "\n")
	head := shortPreview(lines[0], 78)
	if len(lines) > 1 {
		return fmt.Sprintf("  └ %s (+%d lines)", head, len(lines)-1)
	}
	return "  └ " + head
}
