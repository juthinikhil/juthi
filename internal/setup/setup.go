package setup

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"juthi/internal/config"
	"juthi/internal/rag"
)

type Hardware struct {
	CPUCores      int
	PhysicalCores int
	RAMGiB        int
	GPUName       string
	VRAMMiB       int
}

type DetectedModel struct {
	Name      string
	BlobPath  string
	SizeGB    float64
	HasMMProj bool
	IsMoE     bool
	IsHarmony bool
}

func DetectHardware() Hardware {
	hw := Hardware{
		CPUCores:      runtime.NumCPU(),
		PhysicalCores: max(1, runtime.NumCPU()/2),
		GPUName:       "CPU only (no NVIDIA GPU detected)",
	}
	if data, err := os.ReadFile("/proc/meminfo"); err == nil {
		for _, line := range strings.Split(string(data), "\n") {
			if strings.HasPrefix(line, "MemTotal:") {
				fields := strings.Fields(line)
				if len(fields) >= 2 {
					kb, _ := strconv.Atoi(fields[1])
					hw.RAMGiB = kb / (1024 * 1024)
				}
				break
			}
		}
	}
	if out, err := exec.Command("nvidia-smi", "--query-gpu=name,memory.total", "--format=csv,noheader,nounits").Output(); err == nil {
		line := strings.TrimSpace(strings.Split(string(out), "\n")[0])
		parts := strings.Split(line, ",")
		if len(parts) == 2 {
			hw.GPUName = strings.TrimSpace(parts[0])
			hw.VRAMMiB, _ = strconv.Atoi(strings.TrimSpace(parts[1]))
		}
	}
	return hw
}

// DetectOllamaModels reads installed model manifests inside the Docker container
// to find exact GGUF blob paths automatically (no manual SHA256 hunting!).
func DetectOllamaModels(container string) []DetectedModel {
	out, err := exec.Command("docker", "exec", container, "sh", "-c",
		"find /root/.ollama/models/manifests -type f 2>/dev/null | sort").Output()
	if err != nil {
		return nil
	}
	var models []DetectedModel
	for _, mpath := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		mpath = strings.TrimSpace(mpath)
		if mpath == "" {
			continue
		}
		// .../library/qwen3.5/9b -> qwen3.5:9b
		name := manifestToName(mpath)
		raw, err := exec.Command("docker", "exec", container, "cat", mpath).Output()
		if err != nil {
			continue
		}
		var manifest struct {
			Layers []struct {
				MediaType string `json:"mediaType"`
				Digest    string `json:"digest"`
				Size      int64  `json:"size"`
			} `json:"layers"`
		}
		if err := json.Unmarshal(raw, &manifest); err != nil {
			continue
		}
		dm := DetectedModel{Name: name}
		for _, l := range manifest.Layers {
			if strings.Contains(l.MediaType, "image.model") {
				sha := strings.Replace(l.Digest, ":", "-", 1)
				dm.BlobPath = "/root/.ollama/models/blobs/" + sha
				dm.SizeGB = float64(l.Size) / (1024 * 1024 * 1024)
			}
			if strings.Contains(l.MediaType, "image.projector") {
				dm.HasMMProj = true
			}
		}
		lower := strings.ToLower(name)
		dm.IsMoE = strings.Contains(lower, "gpt-oss") || strings.Contains(lower, "moe") || strings.Contains(lower, "a3b") || strings.Contains(lower, "mixtral")
		dm.IsHarmony = strings.Contains(lower, "gpt-oss")
		if dm.BlobPath != "" {
			models = append(models, dm)
		}
	}
	return models
}

func manifestToName(mpath string) string {
	parts := strings.Split(mpath, "/")
	if len(parts) < 2 {
		return filepath.Base(mpath)
	}
	tag := parts[len(parts)-1]
	model := parts[len(parts)-2]
	return model + ":" + tag
}

func RecommendModelConfig(dm DetectedModel, hw Hardware) (config.ModelConfig, string) {
	threads := max(1, hw.PhysicalCores)
	ctx := 16384
	if hw.RAMGiB > 0 && hw.RAMGiB < 12 {
		ctx = 8192
	}
	key := shortKey(dm.Name)
	id := dm.Name
	think := "none"
	reason := ""
	args := []string{
		"-c", strconv.Itoa(ctx),
		"-fa", "on",
		"-ctk", "q8_0",
		"-ctv", "q8_0",
		"-lm", "none",
		"-t", strconv.Itoa(threads),
		"-tb", strconv.Itoa(threads),
		"-b", "512",
		"-ub", "512",
	}

	switch {
	case hw.VRAMMiB == 0:
		args = append(args, "-ngl", "0")
		reason = fmt.Sprintf("CPU-only mode using %d physical cores (avoids hyperthread contention).", threads)
	case dm.IsMoE && hw.VRAMMiB <= 4608:
		// Sweet spot for ~20B MoE on 4 GB VRAM: dense/attention + 1 MoE layer on GPU, rest in RAM
		args = append(args, "--n-cpu-moe", "23", "-ngl", "99", "-fit", "off")
		think = "low"
		reason = fmt.Sprintf("4 GB-class VRAM + MoE: puts dense/attention + 1 expert layer on GPU, remaining experts in RAM (--n-cpu-moe 23, %d threads).", threads)
	case dm.IsMoE && hw.VRAMMiB <= 8192:
		args = append(args, "--n-cpu-moe", "16", "-ngl", "99", "-fit", "off")
		think = "low"
		reason = fmt.Sprintf("6–8 GB VRAM + MoE: keeps more MoE layers on GPU (--n-cpu-moe 16, %d threads).", threads)
	case dm.SizeGB > float64(hw.VRAMMiB)/1024.0*0.85:
		// Dense model larger than VRAM — estimate conservative layer offload
		estLayers := max(4, int((float64(hw.VRAMMiB)-1550.0)/(dm.SizeGB*1024.0/33.0)))
		args = append(args, "-ngl", strconv.Itoa(estLayers), "-fit", "off")
		if dm.HasMMProj {
			id += "-text"
			reason = fmt.Sprintf("Dense model larger than VRAM: skips vision projector (saves ~1 GB VRAM) and offloads ~%d layers to GPU.", estLayers)
		} else {
			reason = fmt.Sprintf("Dense model larger than VRAM: hybrid GPU/RAM split with ~%d layers on GPU.", estLayers)
		}
	default:
		args = append(args, "-ngl", "99", "-fit", "off")
		reason = "Fits completely in VRAM — full GPU offload enabled!"
	}

	if dm.IsHarmony {
		args = append(args, "--no-jinja", "--chat-template", "gpt-oss")
	} else {
		args = append(args, "--jinja")
	}

	return config.ModelConfig{
		Key:          key,
		ID:           id,
		BlobPath:     dm.BlobPath,
		DefaultThink: think,
		Harmony:      dm.IsHarmony,
		Args:         args,
	}, reason
}

func shortKey(name string) string {
	l := strings.ToLower(name)
	for _, s := range []string{"20b", "30b", "32b", "14b", "9b", "8b", "7b", "4b", "3b"} {
		if strings.Contains(l, s) {
			return s
		}
	}
	repl := strings.NewReplacer(":", "-", "/", "-")
	return repl.Replace(l)
}

func PrintGuide(app config.Config) {
	hw := DetectHardware()
	fmt.Printf(`
╭──────────────────────────────────────────────────────────────────╮
│  juthi · Low-VRAM High-Billion-Model Architecture Guide         │
╰──────────────────────────────────────────────────────────────────╯

Your Detected Hardware
  CPU:   %d threads (~%d physical cores)
  RAM:   %d GiB
  GPU:   %s (%d MiB VRAM)

How to Run Big Models (9B–20B+) Smoothly on Low VRAM
  1. Prefer Sparse MoE models (e.g. gpt-oss:20b, Qwen3-30B-A3B)
     Only ~3–4B parameters are active per token. Put attention + KV
     cache on GPU and keep inactive expert weights in system RAM
     (--n-cpu-moe N). Huge brain at near-4B compute cost!

  2. Strip unused vision projectors (saves ~900–1,150 MiB VRAM!)
     Running the text GGUF blob without mmproj frees ~25–30%% of a
     4 GB GPU — often doubling offloaded transformer layers.

  3. Match threads to PHYSICAL cores (-t %d, NOT %d)
     Hyperthreading hurts MoE CPU matmul badly. On a 4c/8t laptop,
     -t 4 hit 11.6 tok/s while -t 8 dropped to 7.3 tok/s (-37%%!).

  4. Use Flash Attention + q8_0 KV cache (-fa on -ctk q8_0 -ctv q8_0)
     Cuts context memory ~2x with virtually no quality loss.

  5. Don't blindly enable dynamic MoE PCIe caches
     On laptop PCIe Gen3 x16, --moe-cache-mib 600 actually dropped
     speed from 11.3 -> 7.0 tok/s due to cache thrashing. Pinning
     1 static layer (--n-cpu-moe 23) beat it easily at 11.57 tok/s.

  6. Use zero-VRAM BM25 RAG instead of GPU embedding models
     Save 100%% of your VRAM for the LLM. BM25 searches 3,000+ chunks
     in <1 ms, skips secrets automatically, and excels at exact code,
     IPs, ports, configs, and commands.

  7. Keep prompts tiny & disable wasted thinking
     Default coding agents send 1,600–2,100 tokens just to say "hi".
     juthi sends ~65–120 tokens + sets fast reasoning effort ("low"
     for gpt-oss, "none" for Qwen).

Easy Commands for Beginners
  juthi setup              Interactive wizard (auto-detects GPU & models)
  juthi kb list            See your indexed knowledge-base folders
  juthi kb add <folder>    Add docs/code to RAG & re-index in <0.5s
  juthi kb remove <folder> Remove a folder from RAG
  juthi search "query"     Test RAG retrieval in <1 ms (0 VRAM)
  juthi --rag --ops        Start TUI with your KB + homelab context

Power-User Tweaks
  Edit %s
  Full benchmark & tuning notes: docs/LOW_VRAM_GUIDE.md
`,
		hw.CPUCores, hw.PhysicalCores, hw.RAMGiB, hw.GPUName, hw.VRAMMiB,
		hw.PhysicalCores, hw.CPUCores, config.Path(),
	)
}

func RunWizard(app config.Config) error {
	reader := bufio.NewReader(os.Stdin)
	ask := func(prompt, def string) string {
		fmt.Printf("%s [%s]: ", prompt, def)
		line, _ := reader.ReadString('\n')
		line = strings.TrimSpace(line)
		if line == "" {
			return def
		}
		return line
	}

	hw := DetectHardware()
	fmt.Println("\n=== juthi Guided Setup ===")
	fmt.Printf("Detected: %s (%d MiB VRAM) | %d GiB RAM | %d CPU threads (~%d physical)\n\n",
		hw.GPUName, hw.VRAMMiB, hw.RAMGiB, hw.CPUCores, hw.PhysicalCores)

	container := ask("Docker container running ollama / llama-server", app.Container)
	app.Container = container

	models := DetectOllamaModels(container)
	if len(models) > 0 {
		fmt.Printf("\nFound %d installed Ollama model(s):\n", len(models))
		var configured []config.ModelConfig
		for i, dm := range models {
			mc, reason := RecommendModelConfig(dm, hw)
			note := ""
			if dm.HasMMProj {
				note = " (vision projector skipped for extra VRAM)"
			}
			fmt.Printf("  %d) %s (%.1f GB)%s\n     -> %s\n", i+1, dm.Name, dm.SizeGB, note, reason)
			configured = append(configured, mc)
		}
		app.Models = configured
		defIdx := "1"
		for i, m := range models {
			if m.IsMoE {
				defIdx = strconv.Itoa(i + 1)
				break
			}
		}
		choice := ask("\nChoose default model number", defIdx)
		idx, err := strconv.Atoi(choice)
		if err != nil || idx < 1 || idx > len(configured) {
			idx = 1
		}
		app.DefaultModel = configured[idx-1].Key
	} else {
		fmt.Println("\nCould not auto-detect Ollama models inside `" + container + "` — keeping existing model entries.")
		fmt.Println("You can edit `blob_path` later in " + config.Path())
	}

	fmt.Println("\nKnowledge Base (BM25 RAG, 0 VRAM)")
	fmt.Println("Enter folders to index (comma-separated, or press Enter to keep current):")
	cur := strings.Join(app.RagPaths, ", ")
	if cur == "" {
		home, _ := os.UserHomeDir()
		cur = filepath.Join(home, "docs")
	}
	rawPaths := ask("Folders", cur)
	var ragPaths []string
	for _, p := range strings.Split(rawPaths, ",") {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if strings.HasPrefix(p, "~") {
			if home, err := os.UserHomeDir(); err == nil {
				p = filepath.Join(home, strings.TrimPrefix(p, "~"))
			}
		}
		ragPaths = append(ragPaths, p)
	}
	app.RagPaths = ragPaths

	opsAns := ask("Optional homelab/server summary for --ops (Enter to keep/skip)", app.OpsContext)
	app.OpsContext = opsAns

	if err := config.Save(app); err != nil {
		return err
	}
	fmt.Printf("\nSaved config -> %s\n", config.Path())

	buildAns := strings.ToLower(ask("Build RAG knowledge base index now? (y/n)", "y"))
	if buildAns == "y" || buildAns == "yes" {
		idx, err := rag.Build(rag.DefaultPaths(app), app.RouterBackupDir)
		if err != nil {
			fmt.Printf("Index warning: %v\n", err)
		} else {
			fmt.Printf("Indexed %d files -> %d chunks (%d terms) -> %s\n",
				idx.FileCount, len(idx.Chunks), len(idx.DF), rag.IndexPath())
		}
	}

	fmt.Println("\nAll set! Try:")
	fmt.Println("  juthi          # open the GUI-style TUI")
	fmt.Println("  juthi guide    # learn how to tweak low-VRAM performance")
	fmt.Println("  juthi kb add . # add any folder to your knowledge base")
	return nil
}
