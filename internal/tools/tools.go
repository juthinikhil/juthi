package tools

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"juthi/internal/rag"
)

func Schemas() []map[string]any {
	return []map[string]any{
		{
			"type": "function",
			"function": map[string]any{
				"name":        "read_file",
				"description": "Read a text file (optional 1-indexed line range).",
				"parameters": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"path":       map[string]any{"type": "string"},
						"start_line": map[string]any{"type": "integer"},
						"end_line":   map[string]any{"type": "integer"},
					},
					"required": []string{"path"},
				},
			},
		},
		{
			"type": "function",
			"function": map[string]any{
				"name":        "write_file",
				"description": "Create or overwrite a file.",
				"parameters": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"path":    map[string]any{"type": "string"},
						"content": map[string]any{"type": "string"},
					},
					"required": []string{"path", "content"},
				},
			},
		},
		{
			"type": "function",
			"function": map[string]any{
				"name":        "edit_file",
				"description": "Replace exact text once inside a file.",
				"parameters": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"path":     map[string]any{"type": "string"},
						"old_text": map[string]any{"type": "string"},
						"new_text": map[string]any{"type": "string"},
					},
					"required": []string{"path", "old_text", "new_text"},
				},
			},
		},
		{
			"type": "function",
			"function": map[string]any{
				"name":        "bash",
				"description": "Run a shell command in the current directory.",
				"parameters": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"command": map[string]any{"type": "string"},
					},
					"required": []string{"command"},
				},
			},
		},
		{
			"type": "function",
			"function": map[string]any{
				"name":        "search_kb",
				"description": "Search indexed server, router, and project docs using BM25.",
				"parameters": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"query": map[string]any{"type": "string"},
						"top_k": map[string]any{"type": "integer"},
					},
					"required": []string{"query"},
				},
			},
		},
	}
}

func Execute(name, argsJSON string, ragIdx *rag.Index) string {
	var args map[string]any
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return fmt.Sprintf("error: invalid tool args JSON: %v", err)
	}
	str := func(k string) string {
		if v, ok := args[k].(string); ok {
			return v
		}
		return ""
	}
	num := func(k string) (int, bool) {
		switch v := args[k].(type) {
		case float64:
			return int(v), true
		case int:
			return v, true
		default:
			return 0, false
		}
	}

	switch name {
	case "read_file":
		path := str("path")
		if path == "" {
			return "error: missing path"
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return fmt.Sprintf("error reading %s: %v", path, err)
		}
		lines := strings.Split(string(data), "\n")
		start := 0
		if s, ok := num("start_line"); ok && s > 0 {
			start = s - 1
		}
		if start > len(lines) {
			start = len(lines)
		}
		end := start + 300
		if e, ok := num("end_line"); ok && e > 0 {
			end = e
		}
		if end > len(lines) {
			end = len(lines)
		}
		var sb strings.Builder
		for i := start; i < end; i++ {
			fmt.Fprintf(&sb, "%d: %s\n", i+1, lines[i])
		}
		return truncate(sb.String(), 16000)

	case "write_file":
		path, content := str("path"), str("content")
		if path == "" {
			return "error: missing path"
		}
		if dir := filepath.Dir(path); dir != "" && dir != "." {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				return fmt.Sprintf("error mkdir: %v", err)
			}
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			return fmt.Sprintf("error writing %s: %v", path, err)
		}
		return fmt.Sprintf("wrote %d bytes to %s", len(content), path)

	case "edit_file":
		path, oldText, newText := str("path"), str("old_text"), str("new_text")
		if path == "" || oldText == "" {
			return "error: missing path or old_text"
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return fmt.Sprintf("error reading %s: %v", path, err)
		}
		s := string(data)
		cnt := strings.Count(s, oldText)
		if cnt == 0 {
			return "error: old_text not found"
		}
		if cnt > 1 {
			return fmt.Sprintf("error: old_text matched %d times (must be unique)", cnt)
		}
		updated := strings.Replace(s, oldText, newText, 1)
		if err := os.WriteFile(path, []byte(updated), 0o644); err != nil {
			return fmt.Sprintf("error writing %s: %v", path, err)
		}
		return fmt.Sprintf("edited %s", path)

	case "bash":
		cmdStr := str("command")
		if cmdStr == "" {
			return "error: missing command"
		}
		cmd := exec.Command("bash", "-c", cmdStr)
		var out, errBuf bytes.Buffer
		cmd.Stdout = &out
		cmd.Stderr = &errBuf
		err := cmd.Run()
		code := 0
		if err != nil {
			if ee, ok := err.(*exec.ExitError); ok {
				code = ee.ExitCode()
			} else {
				return fmt.Sprintf("error executing command: %v", err)
			}
		}
		res := fmt.Sprintf("exit=%d\n%s", code, out.String())
		if errBuf.Len() > 0 {
			res += "\nstderr:\n" + errBuf.String()
		}
		return truncate(res, 16000)

	case "search_kb":
		query := str("query")
		if query == "" {
			return "error: missing query"
		}
		topK := 4
		if k, ok := num("top_k"); ok && k >= 1 && k <= 8 {
			topK = k
		}
		idx := ragIdx
		if idx == nil {
			loaded, err := rag.Load()
			if err != nil {
				return fmt.Sprintf("error: %v", err)
			}
			idx = loaded
		}
		return truncate(rag.FormatHits(idx.Search(query, topK)), 8000)

	default:
		return fmt.Sprintf("error: unknown tool `%s`. Use ONLY: read_file, write_file, edit_file, bash, search_kb", name)
	}
}

func truncate(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	return fmt.Sprintf("%s...\n[truncated %d bytes]", s[:maxBytes], len(s)-maxBytes)
}
