package client

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"sort"
	"strings"
	"time"
)

// Shared keep-alive client: tool loops and multi-turn chats reuse one TCP
// connection instead of a fresh handshake per StreamChat call.
var httpClient = &http.Client{
	Timeout: 5 * time.Minute,
	Transport: &http.Transport{
		MaxIdleConns:        4,
		MaxIdleConnsPerHost: 4,
		IdleConnTimeout:     5 * time.Minute,
		DisableCompression:  true,
		DialContext:         (&net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
	},
}

func drainBody(body io.Reader) {
	_, _ = io.Copy(io.Discard, io.LimitReader(body, 4096))
}

type ToolCall struct {
	ID        string
	Name      string
	Arguments string
}

type Result struct {
	Content      string
	Reasoning    string
	ToolCalls    []ToolCall
	PromptTokens int
	OutputTokens int
	Elapsed      time.Duration
	TokPerSec    float64
}

type Callbacks struct {
	OnContent   func(string)
	OnReasoning func(string)
}

type harmonyMode int

const (
	modeUnknown harmonyMode = iota
	modeInHeader
	modeAnalysis
	modeFinal
	modeToolCall
)

type harmonyFilter struct {
	buf       string
	mode      harmonyMode
	toolBuf   strings.Builder
	toolName  string
	toolCalls []ToolCall
	cb        Callbacks
	content   strings.Builder
	reasoning strings.Builder
}

var harmonyMarkers = []string{
	"<|channel|>",
	"<|start|>assistant",
	"<|start|>",
	"<|end|>",
	"<|return|>",
	"<|call|>",
}

var toolPrefixes = []string{"functions.", "repo_browser.", "container."}

func (h *harmonyFilter) push(chunk string) {
	// Fast path: ordinary text with no possible marker prefix skips the
	// 6-marker scan entirely (most tokens in a harmony stream).
	if h.mode != modeInHeader && h.buf == "" && !strings.ContainsRune(chunk, '<') {
		h.emit(chunk)
		return
	}
	h.buf += chunk
	for {
		if h.mode == modeInHeader {
			end := strings.Index(h.buf, "<|message|>")
			if end < 0 {
				return
			}
			header := strings.TrimSpace(h.buf[:end])
			h.buf = h.buf[end+len("<|message|>"):]
			h.enterHeader(header)
			continue
		}

		bestPos := -1
		bestMarker := ""
		for _, m := range harmonyMarkers {
			if pos := strings.Index(h.buf, m); pos >= 0 && (bestPos < 0 || pos < bestPos) {
				bestPos = pos
				bestMarker = m
			}
		}

		if bestPos >= 0 {
			h.emit(h.buf[:bestPos])
			h.buf = h.buf[bestPos+len(bestMarker):]
			switch bestMarker {
			case "<|channel|>":
				h.flushTool()
				h.mode = modeInHeader
			case "<|end|>", "<|return|>", "<|call|>":
				h.flushTool()
				h.mode = modeUnknown
			}
			continue
		}

		if lt := strings.LastIndex(h.buf, "<"); lt >= 0 {
			tail := h.buf[lt:]
			if len(tail) < 20 && (tail == "<" || strings.HasPrefix(tail, "<|")) {
				h.emit(h.buf[:lt])
				h.buf = h.buf[lt:]
				return
			}
		}
		h.emit(h.buf)
		h.buf = ""
		return
	}
}

func (h *harmonyFilter) enterHeader(header string) {
	if idx := strings.Index(header, "to="); idx >= 0 {
		after := header[idx+3:]
		end := len(after)
		for i, r := range after {
			if r == ' ' || r == '\t' || r == '\n' || r == '<' {
				end = i
				break
			}
		}
		name := strings.TrimSpace(after[:end])
		for _, prefix := range toolPrefixes {
			name = strings.TrimPrefix(name, prefix)
		}
		if name != "" {
			h.toolName = name
			h.toolBuf.Reset()
			h.mode = modeToolCall
			return
		}
	}
	switch {
	case strings.HasPrefix(header, "analysis"), strings.HasPrefix(header, "commentary"):
		h.mode = modeAnalysis
	default:
		h.mode = modeFinal
	}
}

func (h *harmonyFilter) flushTool() {
	if h.mode != modeToolCall || h.toolName == "" {
		return
	}
	raw := strings.TrimSpace(h.toolBuf.String())
	args := "{}"
	if strings.HasPrefix(raw, "{") {
		args = raw
	} else if idx := strings.Index(raw, "{"); idx >= 0 {
		args = raw[idx:]
	}
	h.toolCalls = append(h.toolCalls, ToolCall{
		ID:        fmt.Sprintf("call_%d", len(h.toolCalls)),
		Name:      h.toolName,
		Arguments: args,
	})
	h.toolName = ""
	h.toolBuf.Reset()
}

func (h *harmonyFilter) emit(text string) {
	if text == "" {
		return
	}
	switch h.mode {
	case modeInHeader, modeUnknown:
		return
	case modeToolCall:
		h.toolBuf.WriteString(text)
	case modeAnalysis:
		h.reasoning.WriteString(text)
		if h.cb.OnReasoning != nil {
			h.cb.OnReasoning(text)
		}
	case modeFinal:
		h.content.WriteString(text)
		if h.cb.OnContent != nil {
			h.cb.OnContent(text)
		}
	}
}

func (h *harmonyFilter) finish() {
	if h.buf != "" && h.mode != modeInHeader {
		h.emit(h.buf)
	}
	h.buf = ""
	h.flushTool()
}

type sseToolCall struct {
	Index    int    `json:"index"`
	ID       string `json:"id"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

type sseChoice struct {
	Delta struct {
		Content          string        `json:"content"`
		Reasoning        string        `json:"reasoning"`
		ReasoningContent string        `json:"reasoning_content"`
		ToolCalls        []sseToolCall `json:"tool_calls"`
	} `json:"delta"`
}

type sseChunk struct {
	Choices []sseChoice `json:"choices"`
	Usage   *struct {
		PromptTokens     int `json:"prompt_tokens"`
		CompletionTokens int `json:"completion_tokens"`
	} `json:"usage"`
	Timings *struct {
		PredictedPerSecond float64 `json:"predicted_per_second"`
	} `json:"timings"`
}

var (
	sseDataPrefix = []byte("data:")
	sseDoneToken  = []byte("[DONE]")
)

func StreamChat(
	ctx context.Context,
	endpoint string,
	model string,
	harmony bool,
	messages []map[string]any,
	toolSchemas []map[string]any,
	useTools bool,
	effort string,
	maxTokens int,
	temperature float64,
	cb Callbacks,
) (Result, error) {
	payload := map[string]any{
		"model":          model,
		"messages":       messages,
		"stream":         true,
		"stream_options": map[string]any{"include_usage": true},
		"cache_prompt":   true,
		"max_tokens":     maxTokens,
		"temperature":    temperature,
	}
	if useTools && !harmony {
		payload["tools"] = toolSchemas
	}
	if effort != "" {
		payload["reasoning_effort"] = effort
		if strings.EqualFold(effort, "none") || strings.EqualFold(effort, "off") {
			payload["chat_template_kwargs"] = map[string]any{"enable_thinking": false}
		}
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return Result{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint+"/v1/chat/completions", bytes.NewReader(body))
	if err != nil {
		return Result{}, err
	}
	req.Header.Set("Content-Type", "application/json")

	t0 := time.Now()
	resp, err := httpClient.Do(req)
	if err != nil {
		return Result{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 240))
		msg := strings.TrimSpace(string(errBody))
		if msg != "" {
			return Result{}, fmt.Errorf("HTTP %d from %s: %s", resp.StatusCode, endpoint, msg)
		}
		return Result{}, fmt.Errorf("HTTP %d from %s", resp.StatusCode, endpoint)
	}

	var res Result
	hf := &harmonyFilter{cb: cb}
	var plainContent, plainReasoning strings.Builder
	tcMap := map[int]*ToolCall{}

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	var chunk sseChunk
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if !bytes.HasPrefix(line, sseDataPrefix) {
			continue
		}
		data := bytes.TrimSpace(line[len(sseDataPrefix):])
		if len(data) == 0 {
			continue
		}
		if bytes.Equal(data, sseDoneToken) {
			drainBody(resp.Body)
			break
		}
		chunk = sseChunk{}
		if err := json.Unmarshal(data, &chunk); err != nil {
			continue
		}
		if chunk.Usage != nil {
			res.PromptTokens = chunk.Usage.PromptTokens
			res.OutputTokens = chunk.Usage.CompletionTokens
		}
		if chunk.Timings != nil && chunk.Timings.PredictedPerSecond > 0 {
			res.TokPerSec = chunk.Timings.PredictedPerSecond
		}
		if len(chunk.Choices) == 0 {
			continue
		}
		d := chunk.Choices[0].Delta
		r := d.ReasoningContent
		if r == "" {
			r = d.Reasoning
		}
		if r != "" {
			plainReasoning.WriteString(r)
			if cb.OnReasoning != nil {
				cb.OnReasoning(r)
			}
		}
		if d.Content != "" {
			if harmony {
				hf.push(d.Content)
			} else {
				plainContent.WriteString(d.Content)
				if cb.OnContent != nil {
					cb.OnContent(d.Content)
				}
			}
		}
		for _, tc := range d.ToolCalls {
			entry, ok := tcMap[tc.Index]
			if !ok {
				entry = &ToolCall{ID: fmt.Sprintf("call_%d", tc.Index)}
				tcMap[tc.Index] = entry
			}
			if tc.ID != "" {
				entry.ID = tc.ID
			}
			entry.Name += tc.Function.Name
			entry.Arguments += tc.Function.Arguments
		}
	}
	if err := scanner.Err(); err != nil && ctx.Err() == nil {
		return Result{}, err
	}

	if harmony {
		hf.finish()
		res.Content = hf.content.String()
		res.Reasoning = hf.reasoning.String()
		res.ToolCalls = hf.toolCalls
	} else {
		res.Content = plainContent.String()
		res.Reasoning = plainReasoning.String()
		var keys []int
		for k := range tcMap {
			keys = append(keys, k)
		}
		sort.Ints(keys)
		for _, k := range keys {
			res.ToolCalls = append(res.ToolCalls, *tcMap[k])
		}
	}
	res.Elapsed = time.Since(t0)
	if res.TokPerSec == 0 && res.OutputTokens > 0 && res.Elapsed.Seconds() > 0 {
		res.TokPerSec = float64(res.OutputTokens) / res.Elapsed.Seconds()
	}
	return res, nil
}
