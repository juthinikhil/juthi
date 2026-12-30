package cluster

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"juthi/internal/config"
)

// Snapshot describes live connectivity across both laptops and their MCP bridges.
type Snapshot struct {
	LocalNode        string
	PeerNode         string
	LocalOllamaUp    bool
	LocalOllamaMs    int64
	PeerOllamaUp     bool
	PeerOllamaMs     int64
	LocalBridgeUp    bool
	PeerBridgeUp     bool
	LocalModels      []string
	PeerModels       []string
	LocalActiveModel string
	PeerActiveModel  string
	CheckedAt        time.Time
}

type AgentReply struct {
	Target  string
	OK      bool
	Elapsed time.Duration
	Text    string
}

var probeClient = &http.Client{Timeout: 1200 * time.Millisecond}
var rpcClient = &http.Client{Timeout: 135 * time.Second}

func resolveDefaults(cfg config.Config) config.ClusterConfig {
	c := cfg.Cluster
	home, _ := os.UserHomeDir()
	if runtime.GOOS == "windows" {
		if c.NodeName == "" {
			c.NodeName = "desktop"
		}
		if c.PeerName == "" {
			c.PeerName = "juthi"
		}
		if c.LocalBridgeURL == "" {
			c.LocalBridgeURL = "http://127.0.0.1:8765"
		}
		if c.PeerBridgeURL == "" {
			c.PeerBridgeURL = "http://127.0.0.1:14319"
		}
		if c.LocalTokenFile == "" {
			c.LocalTokenFile = filepath.Join(home, "agent-bridge", "token.txt")
		}
		if c.PeerTokenFile == "" {
			c.PeerTokenFile = filepath.Join(home, ".config", "agent-bridge", "juthi_token")
		}
	} else {
		if c.NodeName == "" {
			c.NodeName = "juthi"
		}
		if c.PeerName == "" {
			c.PeerName = "desktop"
		}
		if c.LocalBridgeURL == "" {
			c.LocalBridgeURL = "http://127.0.0.1:4319"
		}
		if c.PeerBridgeURL == "" {
			c.PeerBridgeURL = "http://127.0.0.1:18765"
		}
		if c.LocalTokenFile == "" {
			c.LocalTokenFile = filepath.Join(home, ".config", "agent-bridge", "token")
		}
		if c.PeerTokenFile == "" {
			c.PeerTokenFile = filepath.Join(home, ".config", "agent-bridge", "laptop_token")
		}
	}
	return c
}

func checkHealth(baseURL string) bool {
	if baseURL == "" {
		return false
	}
	resp, err := probeClient.Get(strings.TrimRight(baseURL, "/") + "/health")
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 512))
	return resp.StatusCode == http.StatusOK
}

func probeOllama(baseURL string) (bool, int64, []string, string) {
	if baseURL == "" {
		return false, 0, nil, ""
	}
	base := strings.TrimRight(baseURL, "/")
	t0 := time.Now()
	resp, err := probeClient.Get(base + "/api/tags")
	if err == nil {
		ms := time.Since(t0).Milliseconds()
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
		resp.Body.Close()
		if readErr == nil && resp.StatusCode == http.StatusOK {
			var tags struct {
				Models []struct {
					Name string `json:"name"`
				} `json:"models"`
			}
			_ = json.Unmarshal(body, &tags)
			var names []string
			for _, m := range tags.Models {
				names = append(names, m.Name)
			}
			active := ""
			if pResp, err := probeClient.Get(base + "/api/ps"); err == nil {
				pb, _ := io.ReadAll(io.LimitReader(pResp.Body, 32*1024))
				pResp.Body.Close()
				var ps struct {
					Models []struct {
						Name string `json:"name"`
					} `json:"models"`
				}
				if json.Unmarshal(pb, &ps) == nil && len(ps.Models) > 0 {
					active = ps.Models[0].Name
				}
			}
			return true, ms, names, active
		}
	}
	// Fallback for OpenAI-compatible engines (Strata, PolyStrata, llama-server).
	t0 = time.Now()
	if hResp, err := probeClient.Get(base + "/health"); err == nil {
		hb, _ := io.ReadAll(io.LimitReader(hResp.Body, 4096))
		hResp.Body.Close()
		if hResp.StatusCode == http.StatusOK {
			ms := time.Since(t0).Milliseconds()
			var h struct {
				Model string `json:"model"`
			}
			_ = json.Unmarshal(hb, &h)
			var names []string
			if h.Model != "" {
				names = []string{h.Model}
			}
			if mResp, err := probeClient.Get(base + "/v1/models"); err == nil {
				mb, _ := io.ReadAll(io.LimitReader(mResp.Body, 64*1024))
				mResp.Body.Close()
				var ml struct {
					Data []struct {
						ID string `json:"id"`
					} `json:"data"`
				}
				if json.Unmarshal(mb, &ml) == nil && len(ml.Data) > 0 {
					names = nil
					for _, item := range ml.Data {
						names = append(names, item.ID)
					}
					if h.Model == "" {
						h.Model = ml.Data[0].ID
					}
				}
			}
			return true, ms, names, h.Model
		}
	}
	return false, 0, nil, ""
}

func Probe(cfg config.Config) Snapshot {
	c := resolveDefaults(cfg)
	snap := Snapshot{
		LocalNode: c.NodeName,
		PeerNode:  c.PeerName,
		CheckedAt: time.Now(),
	}
	var wg sync.WaitGroup
	wg.Add(4)
	go func() {
		defer wg.Done()
		snap.LocalOllamaUp, snap.LocalOllamaMs, snap.LocalModels, snap.LocalActiveModel = probeOllama(cfg.OllamaURL)
	}()
	go func() {
		defer wg.Done()
		snap.PeerOllamaUp, snap.PeerOllamaMs, snap.PeerModels, snap.PeerActiveModel = probeOllama(c.PeerOllamaURL)
	}()
	go func() {
		defer wg.Done()
		snap.LocalBridgeUp = checkHealth(c.LocalBridgeURL)
	}()
	go func() {
		defer wg.Done()
		snap.PeerBridgeUp = checkHealth(c.PeerBridgeURL)
	}()
	wg.Wait()
	return snap
}

func DefaultTargets() []string {
	return []string{"desktop:agy", "juthi:agy", "juthi:qwen", "juthi:opencode"}
}

func readToken(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func callMCPTool(ctx context.Context, baseURL, token, callerHeader, toolName string, args map[string]any) (string, bool) {
	if token == "" {
		return fmt.Sprintf("missing bearer token for %s", baseURL), false
	}
	endpoint := strings.TrimRight(baseURL, "/") + "/mcp"
	post := func(payload map[string]any, sid string) (string, []byte, error) {
		raw, _ := json.Marshal(payload)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
		if err != nil {
			return "", nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set(callerHeader, "juthi-tui")
		if sid != "" {
			req.Header.Set("Mcp-Session-Id", sid)
		}
		resp, err := rpcClient.Do(req)
		if err != nil {
			return "", nil, err
		}
		defer resp.Body.Close()
		b, err := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
		if resp.StatusCode >= 300 {
			return "", b, fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
		}
		return resp.Header.Get("Mcp-Session-Id"), b, err
	}

	sid, _, err := post(map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "initialize",
		"params": map[string]any{
			"protocolVersion": "2024-11-05",
			"capabilities":    map[string]any{},
			"clientInfo":      map[string]any{"name": "juthi-tui", "version": "2.0"},
		},
	}, "")
	if err != nil {
		return err.Error(), false
	}
	_, _, _ = post(map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized", "params": map[string]any{}}, sid)

	_, body, err := post(map[string]any{
		"jsonrpc": "2.0",
		"id":      2,
		"method":  "tools/call",
		"params":  map[string]any{"name": toolName, "arguments": args},
	}, sid)
	if err != nil {
		return err.Error(), false
	}
	var outer struct {
		Result struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
			IsError bool `json:"isError"`
		} `json:"result"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &outer); err != nil {
		return string(body), false
	}
	if outer.Error != nil {
		return outer.Error.Message, false
	}
	if len(outer.Result.Content) == 0 {
		return "(empty response)", !outer.Result.IsError
	}
	text := outer.Result.Content[0].Text
	var inner map[string]any
	if json.Unmarshal([]byte(text), &inner) == nil {
		if jObj, ok := inner["json"].(map[string]any); ok {
			if r, ok := jObj["response"].(string); ok && r != "" {
				return strings.TrimSpace(r), !outer.Result.IsError && inner["ok"] != false
			}
		}
		for _, k := range []string{"output", "response", "error"} {
			if s, ok := inner[k].(string); ok && s != "" {
				return strings.TrimSpace(s), k != "error" && !outer.Result.IsError
			}
		}
	}
	return strings.TrimSpace(text), !outer.Result.IsError
}

func AskOne(ctx context.Context, cfg config.Config, target, prompt, mode string) AgentReply {
	c := resolveDefaults(cfg)
	t0 := time.Now()
	if mode != "edit" {
		mode = "plan"
	}
	// Resolve which bridge hosts desktop vs juthi depending on where juthi CLI runs.
	isWin := runtime.GOOS == "windows"
	juthiURL := c.LocalBridgeURL
	juthiTok := readToken(c.LocalTokenFile)
	deskURL := c.PeerBridgeURL
	deskTok := readToken(c.PeerTokenFile)
	if isWin {
		juthiURL, deskURL = deskURL, juthiURL
		juthiTok, deskTok = deskTok, juthiTok
	}

	var text string
	var ok bool
	switch strings.ToLower(strings.TrimSpace(target)) {
	case "desktop:agy", "desktop", "win:agy":
		text, ok = callMCPTool(ctx, deskURL, deskTok, "X-Agent-Caller", "ask_agy", map[string]any{
			"prompt":    prompt,
			"read_only": mode != "edit",
			"timeout":   120,
		})
	case "juthi:agy":
		text, ok = callMCPTool(ctx, juthiURL, juthiTok, "X-Bridge-Caller", "ask_agy", map[string]any{
			"prompt":          prompt,
			"mode":            mode,
			"timeout_seconds": 120,
		})
	case "juthi:qwen", "qwen":
		text, ok = callMCPTool(ctx, juthiURL, juthiTok, "X-Bridge-Caller", "ask_qwen", map[string]any{
			"prompt":          prompt,
			"mode":            mode,
			"timeout_seconds": 120,
		})
	case "juthi:opencode", "opencode":
		text, ok = callMCPTool(ctx, juthiURL, juthiTok, "X-Bridge-Caller", "ask_opencode", map[string]any{
			"prompt":          prompt,
			"mode":            mode,
			"timeout_seconds": 120,
		})
	default:
		return AgentReply{Target: target, OK: false, Elapsed: time.Since(t0), Text: "unknown target (use desktop:agy, juthi:agy, juthi:qwen, juthi:opencode)"}
	}
	if len(text) > 4000 {
		text = text[:4000] + "\n...[truncated]"
	}
	return AgentReply{Target: target, OK: ok, Elapsed: time.Since(t0), Text: text}
}

func Broadcast(ctx context.Context, cfg config.Config, targets []string, prompt, mode string) []AgentReply {
	if len(targets) == 0 {
		targets = DefaultTargets()
	}
	out := make([]AgentReply, 0, len(targets))
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, t := range targets {
		wg.Add(1)
		go func(target string) {
			defer wg.Done()
			rep := AskOne(ctx, cfg, target, prompt, mode)
			mu.Lock()
			out = append(out, rep)
			mu.Unlock()
		}(t)
	}
	wg.Wait()
	sort.Slice(out, func(i, j int) bool { return out[i].Target < out[j].Target })
	return out
}
