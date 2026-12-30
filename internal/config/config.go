package config

import (
	"encoding/json"
	"os"
	"path/filepath"
)

type ModelConfig struct {
	Key               string   `json:"key"`
	ID                string   `json:"id"`
	Role              string   `json:"role,omitempty"` // "builder", "thinker", "moe"
	BlobPath          string   `json:"blob_path"`
	DefaultThink      string   `json:"default_think"`
	Harmony           bool     `json:"harmony"`
	Endpoint          string   `json:"endpoint,omitempty"`
	FallbackEndpoints []string `json:"fallback_endpoints,omitempty"`
	MaxTokens         int      `json:"max_tokens,omitempty"`
	Temperature       *float64 `json:"temperature,omitempty"`
	Args              []string `json:"args"`
}

type ClusterConfig struct {
	NodeName       string `json:"node_name,omitempty"`
	PeerName       string `json:"peer_name,omitempty"`
	PeerOllamaURL  string `json:"peer_ollama_url,omitempty"`
	LocalBridgeURL string `json:"local_bridge_url,omitempty"`
	PeerBridgeURL  string `json:"peer_bridge_url,omitempty"`
	LocalTokenFile string `json:"local_token_file,omitempty"`
	PeerTokenFile  string `json:"peer_token_file,omitempty"`
	ThinkerModel   string `json:"thinker_model,omitempty"`
	BuilderModel   string `json:"builder_model,omitempty"`
	MoEModel       string `json:"moe_model,omitempty"`
	PairMode       bool   `json:"pair_mode,omitempty"`
	PairMaxRounds  int    `json:"pair_max_rounds,omitempty"`
}

type Config struct {
	AppName         string        `json:"app_name"`
	Container       string        `json:"container"`
	Port            int           `json:"port"`
	OllamaURL       string        `json:"ollama_url"`
	BackendPath     string        `json:"backend_path"`
	LDLibraryPath   string        `json:"ld_library_path"`
	LlamaServerBin  string        `json:"llama_server_bin"`
	ContextWindow   int           `json:"context_window"`
	DefaultModel    string        `json:"default_model"`
	Theme           string        `json:"theme,omitempty"`
	SystemPrompt    string        `json:"system_prompt"`
	OpsContext      string        `json:"ops_context"`
	RagPaths        []string      `json:"rag_paths"`
	IncludeTopSh    bool          `json:"include_top_sh"`
	RouterBackupDir string        `json:"router_backup_dir"`
	Cluster         ClusterConfig `json:"cluster,omitempty"`
	Models          []ModelConfig `json:"models"`
}

func Path() string {
	if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" {
		return filepath.Join(xdg, "juthi", "config.json")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "config.json"
	}
	return filepath.Join(home, ".config", "juthi", "config.json")
}

func Default() Config {
	home, _ := os.UserHomeDir()
	var defaultRag []string
	for _, rel := range []string{"docs", "projects"} {
		p := filepath.Join(home, rel)
		if _, err := os.Stat(p); err == nil {
			defaultRag = append(defaultRag, p)
		}
	}
	return Config{
		AppName:        "juthi",
		Container:      "ollama",
		Port:           18080,
		OllamaURL:      "http://127.0.0.1:11434",
		BackendPath:    "/usr/lib/ollama/cuda_v12/libggml-cuda.so",
		LDLibraryPath:  "/usr/lib/ollama/cuda_v12:/usr/lib/ollama:/usr/local/nvidia/lib:/usr/local/nvidia/lib64",
		LlamaServerBin: "/usr/lib/ollama/llama-server",
		ContextWindow:  16384,
		DefaultModel:   "default",
		SystemPrompt:   "You are a concise local coding and ops assistant. Be direct, minimal, and accurate. Use tools when inspecting or editing files. Prefer targeted edits over rewriting whole files.",
		OpsContext:     "",
		RagPaths:       defaultRag,
		IncludeTopSh:   false,
		Models: []ModelConfig{
			{
				Key:          "default",
				ID:           "local-model",
				BlobPath:     "/root/.ollama/models/blobs/YOUR_MODEL_BLOB_SHA256",
				DefaultThink: "low",
				Harmony:      false,
				Args: []string{
					"-ngl", "99",
					"-c", "16384",
					"-fa", "on",
					"-ctk", "q8_0",
					"-ctv", "q8_0",
					"-t", "4",
					"-tb", "4",
					"--jinja",
				},
			},
		},
	}
}

func Load() Config {
	cfg := Default()
	data, err := os.ReadFile(Path())
	if err != nil {
		return cfg
	}
	_ = json.Unmarshal(data, &cfg)
	if cfg.Port <= 0 {
		cfg.Port = 18080
	}
	if cfg.ContextWindow <= 0 {
		cfg.ContextWindow = 16384
	}
	if cfg.AppName == "" {
		cfg.AppName = "juthi"
	}
	if cfg.Container == "" {
		cfg.Container = "ollama"
	}
	if cfg.OllamaURL == "" {
		cfg.OllamaURL = "http://127.0.0.1:11434"
	}
	if cfg.LlamaServerBin == "" {
		cfg.LlamaServerBin = "/usr/lib/ollama/llama-server"
	}
	return cfg
}

func Save(cfg Config) error {
	p := Path()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	blob, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(p, blob, 0o644)
}
