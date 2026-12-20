package session

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

type Saved struct {
	Name      string           `json:"name"`
	Model     string           `json:"model"`
	UpdatedAt string           `json:"updated_at"`
	Messages  []map[string]any `json:"messages"`
}

func Dir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ".juthi_sessions"
	}
	return filepath.Join(home, ".juthi_sessions")
}

func sanitize(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return "last"
	}
	var sb strings.Builder
	for _, r := range name {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' {
			sb.WriteRune(r)
		} else {
			sb.WriteRune('-')
		}
	}
	out := strings.Trim(sb.String(), ".-")
	if out == "" {
		return "last"
	}
	return out
}

func Save(name, model string, messages []map[string]any) (string, error) {
	dir := Dir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	clean := sanitize(name)
	s := Saved{
		Name:      clean,
		Model:     model,
		UpdatedAt: time.Now().Format(time.RFC3339),
		Messages:  messages,
	}
	blob, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return "", err
	}
	path := filepath.Join(dir, clean+".json")
	if err := os.WriteFile(path, blob, 0o644); err != nil {
		return "", err
	}
	// Also refresh `last.json` pointer when saving a named session
	if clean != "last" {
		_ = os.WriteFile(filepath.Join(dir, "last.json"), blob, 0o644)
	}
	return path, nil
}

func Load(name string) (*Saved, error) {
	clean := sanitize(name)
	path := filepath.Join(Dir(), clean+".json")
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("session `%s` not found (%s)", clean, path)
	}
	var s Saved
	if err := json.Unmarshal(data, &s); err != nil {
		return nil, fmt.Errorf("corrupt session `%s`: %w", clean, err)
	}
	return &s, nil
}

func List() ([]Saved, error) {
	dir := Dir()
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []Saved
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		var s Saved
		if err := json.Unmarshal(data, &s); err != nil {
			continue
		}
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].UpdatedAt > out[j].UpdatedAt })
	return out, nil
}

func ExportMarkdown(path string, model string, messages []map[string]any) error {
	var sb strings.Builder
	fmt.Fprintf(&sb, "# juthi session (%s)\n\n_Exported: %s_\n\n", model, time.Now().Format("2006-01-02 15:04:05"))
	for _, m := range messages {
		role, _ := m["role"].(string)
		if role == "system" {
			continue
		}
		content, _ := m["content"].(string)
		if strings.TrimSpace(content) == "" {
			continue
		}
		fmt.Fprintf(&sb, "## %s\n\n%s\n\n---\n\n", strings.ToUpper(role), content)
	}
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	return os.WriteFile(path, []byte(sb.String()), 0o644)
}
