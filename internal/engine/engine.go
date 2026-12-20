package engine

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"os/exec"
	"strings"
	"time"

	"juthi/internal/config"
)

type Preset struct {
	Key          string
	ID           string
	BlobPath     string
	DefaultThink string
	Harmony      bool
	Args         []string
}

func FromConfig(m config.ModelConfig) Preset {
	return Preset{
		Key:          m.Key,
		ID:           m.ID,
		BlobPath:     m.BlobPath,
		DefaultThink: m.DefaultThink,
		Harmony:      m.Harmony,
		Args:         m.Args,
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
	c := &http.Client{Timeout: 1500 * time.Millisecond}
	resp, err := c.Get(endpoint + "/health")
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == http.StatusOK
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

func UnloadOllama(app config.Config) {
	c := &http.Client{Timeout: 5 * time.Second}
	resp, err := c.Get(strings.TrimRight(app.OllamaURL, "/") + "/api/ps")
	if err != nil {
		return
	}
	defer resp.Body.Close()
	var data struct {
		Models []struct {
			Name string `json:"name"`
		} `json:"models"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&data); err != nil {
		return
	}
	for _, m := range data.Models {
		body, _ := json.Marshal(map[string]any{"model": m.Name, "keep_alive": 0})
		req, err := http.NewRequest(http.MethodPost, strings.TrimRight(app.OllamaURL, "/")+"/api/generate", bytes.NewReader(body))
		if err != nil {
			continue
		}
		req.Header.Set("Content-Type", "application/json")
		if r, err := c.Do(req); err == nil {
			r.Body.Close()
		}
	}
}

func Stop(app config.Config) error {
	script := fmt.Sprintf(
		"for p in $(ps -eo pid,args | grep '[l]lama-server' | grep -- '--port %d' | awk '{print $1}'); do kill -TERM $p 2>/dev/null || true; done; sleep 1; "+
			"for p in $(ps -eo pid,args | grep '[l]lama-server' | grep -- '--port %d' | awk '{print $1}'); do kill -9 $p 2>/dev/null || true; done",
		app.Port, app.Port,
	)
	out, err := exec.Command("docker", "exec", app.Container, "sh", "-c", script).CombinedOutput()
	if err != nil {
		return fmt.Errorf("stop failed: %s (%w)", strings.TrimSpace(string(out)), err)
	}
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) && ActiveModel(app) != "" {
		time.Sleep(250 * time.Millisecond)
	}
	return nil
}

func Start(app config.Config, p Preset, logFn func(string)) (string, error) {
	ep, err := Endpoint(app)
	if err != nil {
		return "", err
	}
	if IsHealthy(ep) {
		if ActiveModel(app) == p.ID {
			return ep, nil
		}
		if logFn != nil {
			logFn(fmt.Sprintf("Switching engine to %s...", p.ID))
		}
		if err := Stop(app); err != nil {
			return "", err
		}
	}

	UnloadOllama(app)
	time.Sleep(700 * time.Millisecond)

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
	for time.Now().Before(deadline) {
		if IsHealthy(ep) {
			if logFn != nil {
				logFn(fmt.Sprintf("Ready in %.1fs | VRAM: %s | %s/v1", time.Since(t0).Seconds(), VRAMUsage(), ep))
			}
			return ep, nil
		}
		if time.Since(t0) > 3*time.Second && ActiveModel(app) == "" {
			tail, _ := exec.Command("docker", "exec", app.Container, "tail", "-n", "20", "/tmp/juthi.log").Output()
			return "", fmt.Errorf("llama-server exited early:\n%s", strings.TrimSpace(string(tail)))
		}
		time.Sleep(500 * time.Millisecond)
	}
	return "", fmt.Errorf("timed out waiting for llama-server /health")
}
