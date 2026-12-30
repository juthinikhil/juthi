package engine

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"juthi/internal/config"
)

var ollamaClient = &http.Client{
	Timeout: 5 * time.Second,
	Transport: &http.Transport{
		MaxIdleConnsPerHost: 2,
		IdleConnTimeout:     60 * time.Second,
		DisableCompression:  true,
	},
}

var healthClient = &http.Client{
	Timeout: 1500 * time.Millisecond,
	Transport: &http.Transport{
		MaxIdleConnsPerHost: 2,
		IdleConnTimeout:     60 * time.Second,
		DisableCompression:  true,
	},
}

type Preset struct {
	Key               string
	ID                string
	Role              string
	BlobPath          string
	DefaultThink      string
	Harmony           bool
	Endpoint          string
	FallbackEndpoints []string
	MaxTokens         int
	Temperature       *float64
	Args              []string
}

func FromConfig(m config.ModelConfig) Preset {
	return Preset{
		Key:               m.Key,
		ID:                m.ID,
		Role:              m.Role,
		BlobPath:          m.BlobPath,
		DefaultThink:      m.DefaultThink,
		Harmony:           m.Harmony,
		Endpoint:          m.Endpoint,
		FallbackEndpoints: m.FallbackEndpoints,
		MaxTokens:         m.MaxTokens,
		Temperature:       m.Temperature,
		Args:              m.Args,
	}
}

func DefaultPreset(app config.Config) Preset {
	for _, m := range app.Models {
		if strings.EqualFold(m.Key, app.DefaultModel) || strings.EqualFold(m.ID, app.DefaultModel) {
			return FromConfig(m)
		}
	}
	if len(app.Models) > 0 {
		return FromConfig(app.Models[0])
	}
	return FromConfig(config.Default().Models[0])
}

func ParsePreset(app config.Config, s string) (Preset, bool) {
	q := strings.ToLower(strings.TrimSpace(s))
	for _, m := range app.Models {
		if strings.ToLower(m.Key) == q || strings.ToLower(m.ID) == q || strings.HasPrefix(strings.ToLower(m.ID), q) {
			return FromConfig(m), true
		}
	}
	return Preset{}, false
}

func ContainerIP(app config.Config) (string, error) {
	out, err := exec.Command("docker", "inspect", "-f", "{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}", app.Container).Output()
	if err != nil {
		return "", fmt.Errorf("docker inspect failed for `%s`: %w", app.Container, err)
	}
	ip := strings.TrimSpace(string(out))
	if ip == "" {
		return "", fmt.Errorf("no IP found for container `%s`", app.Container)
	}
	return ip, nil
}

func Endpoint(app config.Config) (string, error) {
	ip, err := ContainerIP(app)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("http://%s:%d", ip, app.Port), nil
}

func IsHealthy(endpoint string) bool {
	resp, err := healthClient.Get(endpoint + "/health")
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	return resp.StatusCode == http.StatusOK
}

func endpointCachePath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".cache", "juthi", "endpoint")
}

// warmEndpoint verifies a cached container endpoint with a single HTTP GET to
// /v1/models (proves both health and active model ID), skipping docker CLI calls.
func warmEndpoint(app config.Config, p Preset) (string, bool) {
	cp := endpointCachePath()
	if cp == "" {
		return "", false
	}
	data, err := os.ReadFile(cp)
	if err != nil {
		return "", false
	}
	ep := strings.TrimSpace(string(data))
	if ep == "" {
		return "", false
	}
	resp, err := healthClient.Get(ep + "/v1/models")
	if err != nil {
		return "", false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return "", false
	}
	var models struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&models); err != nil {
		return "", false
	}
	for _, m := range models.Data {
		if m.ID == p.ID {
			return ep, true
		}
	}
	return "", false
}

func saveEndpointCache(ep string) {
	cp := endpointCachePath()
	if cp == "" {
		return
	}
	_ = os.MkdirAll(filepath.Dir(cp), 0o755)
	_ = os.WriteFile(cp, []byte(ep), 0o644)
}

func ActiveModel(app config.Config) string {
	script := fmt.Sprintf("ps -eo args | grep '[l]lama-server' | grep -- '--port %d' | head -n 1", app.Port)
	out, err := exec.Command("docker", "exec", app.Container, "sh", "-c", script).Output()
	if err != nil {
		return ""
	}
	line := strings.TrimSpace(string(out))
	if line == "" {
		return ""
	}
	for _, m := range app.Models {
		if m.BlobPath != "" && strings.Contains(line, m.BlobPath) {
			return m.ID
		}
		if m.ID != "" && strings.Contains(line, "--alias "+m.ID) {
			return m.ID
		}
	}
	return "custom"
}

func VRAMUsage() string {
	out, err := exec.Command("nvidia-smi", "--query-gpu=memory.used,memory.total", "--format=csv,noheader").Output()
	if err != nil {
		return "unknown"
	}
	return strings.TrimSpace(string(out))
}

func UnloadOllama(app config.Config) bool {
	resp, err := ollamaClient.Get(strings.TrimRight(app.OllamaURL, "/") + "/api/ps")
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	var data struct {
		Models []struct {
			Name string `json:"name"`
		} `json:"models"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&data); err != nil {
		return false
	}
	unloaded := false
	for _, m := range data.Models {
		body, _ := json.Marshal(map[string]any{"model": m.Name, "keep_alive": 0})
		req, err := http.NewRequest(http.MethodPost, strings.TrimRight(app.OllamaURL, "/")+"/api/generate", bytes.NewReader(body))
		if err != nil {
			continue
		}
		req.Header.Set("Content-Type", "application/json")
		if r, err := ollamaClient.Do(req); err == nil {
			_, _ = io.Copy(io.Discard, io.LimitReader(r.Body, 4096))
			r.Body.Close()
			unloaded = true
		}
	}
	return unloaded
}

func Stop(app config.Config) error {
	script := fmt.Sprintf(
		"for p in $(ps -eo pid,args | grep '[l]lama-server' | grep -- '--port %d' | awk '{print $1}'); do kill -TERM $p 2>/dev/null || true; done; "+
			"i=0; while [ $i -lt 32 ]; do ps -eo args | grep '[l]lama-server' | grep -q -- '--port %d' || exit 0; sleep 0.25; i=$((i+1)); done; "+
			"for p in $(ps -eo pid,args | grep '[l]lama-server' | grep -- '--port %d' | awk '{print $1}'); do kill -9 $p 2>/dev/null || true; done",
		app.Port, app.Port, app.Port,
	)
	out, err := exec.Command("docker", "exec", app.Container, "sh", "-c", script).CombinedOutput()
	if err != nil {
		return fmt.Errorf("stop failed: %s (%w)", strings.TrimSpace(string(out)), err)
	}
	return nil
}

// ProbeEndpoint checks /health, /v1/models, and /api/tags (supports Strata, PolyStrata, llama-server, Ollama).
func ProbeEndpoint(endpoint string) (bool, int64, string) {
	base := strings.TrimRight(strings.TrimSpace(endpoint), "/")
	if base == "" {
		return false, 0, ""
	}
	client := &http.Client{Timeout: 800 * time.Millisecond}
	t0 := time.Now()
	if resp, err := client.Get(base + "/health"); err == nil {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			var h struct {
				Status string `json:"status"`
				Model  string `json:"model"`
			}
			_ = json.Unmarshal(body, &h)
			if h.Status == "" || strings.EqualFold(h.Status, "ok") {
				return true, time.Since(t0).Milliseconds(), h.Model
			}
		}
	}
	t0 = time.Now()
	if resp, err := client.Get(base + "/v1/models"); err == nil {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
		resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			var ml struct {
				Data []struct {
					ID string `json:"id"`
				} `json:"data"`
			}
			if json.Unmarshal(body, &ml) == nil && len(ml.Data) > 0 {
				return true, time.Since(t0).Milliseconds(), ml.Data[0].ID
			}
			return true, time.Since(t0).Milliseconds(), ""
		}
	}
	t0 = time.Now()
	if resp, err := client.Get(base + "/api/tags"); err == nil {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
		resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			var tags struct {
				Models []struct {
					Name string `json:"name"`
				} `json:"models"`
			}
			_ = json.Unmarshal(body, &tags)
			model := ""
			if len(tags.Models) > 0 {
				model = tags.Models[0].Name
			}
			return true, time.Since(t0).Milliseconds(), model
		}
	}
	return false, 0, ""
}

// ResolveEndpoint returns the first healthy URL among p.Endpoint and p.FallbackEndpoints.
func ResolveEndpoint(p Preset) (string, bool, int64, string) {
	candidates := make([]string, 0, 1+len(p.FallbackEndpoints))
	if p.Endpoint != "" {
		candidates = append(candidates, p.Endpoint)
	}
	candidates = append(candidates, p.FallbackEndpoints...)
	for _, ep := range candidates {
		clean := strings.TrimRight(strings.TrimSpace(ep), "/")
		if clean == "" {
			continue
		}
		if ok, ms, active := ProbeEndpoint(clean); ok {
			return clean, true, ms, active
		}
	}
	if len(candidates) > 0 {
		return strings.TrimRight(strings.TrimSpace(candidates[0]), "/"), false, 0, ""
	}
	return "", false, 0, ""
}

func Start(app config.Config, p Preset, logFn func(string)) (string, error) {
	if p.Endpoint != "" {
		ep, ok, _, _ := ResolveEndpoint(p)
		if ok {
			return ep, nil
		}
		return strings.TrimRight(p.Endpoint, "/"), nil
	}
	if ep, ok := warmEndpoint(app, p); ok {
		return ep, nil
	}
	ep, err := Endpoint(app)
	if err != nil {
		return "", err
	}
	if IsHealthy(ep) {
		if ActiveModel(app) == p.ID {
			saveEndpointCache(ep)
			return ep, nil
		}
		if logFn != nil {
			logFn(fmt.Sprintf("Switching engine to %s...", p.ID))
		}
		if err := Stop(app); err != nil {
			return "", err
		}
	}

	if UnloadOllama(app) {
		time.Sleep(700 * time.Millisecond)
	}

	envPrefix := ""
	if app.BackendPath != "" {
		envPrefix += fmt.Sprintf("GGML_BACKEND_PATH=%s ", app.BackendPath)
	}
	if app.LDLibraryPath != "" {
		envPrefix += fmt.Sprintf("LD_LIBRARY_PATH=%s ", app.LDLibraryPath)
	}
	cmd := fmt.Sprintf(
		"%snohup %s --model %s --alias %s --host 0.0.0.0 --port %d "+
			"--no-webui --offline -np 1 --log-verbosity 2 %s >/tmp/juthi.log 2>&1 &",
		envPrefix, app.LlamaServerBin, p.BlobPath, p.ID, app.Port, strings.Join(p.Args, " "),
	)
	if logFn != nil {
		logFn(fmt.Sprintf("Starting %s (direct llama-server)...", p.ID))
	}
	t0 := time.Now()
	if out, err := exec.Command("docker", "exec", app.Container, "sh", "-c", cmd).CombinedOutput(); err != nil {
		return "", fmt.Errorf("launch failed: %s (%w)", strings.TrimSpace(string(out)), err)
	}

	deadline := time.Now().Add(90 * time.Second)
	var lastActive time.Time
	for time.Now().Before(deadline) {
		if IsHealthy(ep) {
			saveEndpointCache(ep)
			if logFn != nil {
				logFn(fmt.Sprintf("Ready in %.1fs | VRAM: %s | %s/v1", time.Since(t0).Seconds(), VRAMUsage(), ep))
			}
			return ep, nil
		}
		if time.Since(t0) > 3*time.Second && time.Since(lastActive) >= 2*time.Second {
			lastActive = time.Now()
			if ActiveModel(app) == "" {
				tail, _ := exec.Command("docker", "exec", app.Container, "tail", "-n", "20", "/tmp/juthi.log").Output()
				return "", fmt.Errorf("llama-server exited early:\n%s", strings.TrimSpace(string(tail)))
			}
		}
		time.Sleep(200 * time.Millisecond)
	}
	return "", fmt.Errorf("timed out waiting for llama-server /health")
}
