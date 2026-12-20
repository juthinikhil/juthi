# juthi

**Run 9B–20B+ local AI models on low-VRAM PCs (4–8 GB GPU) — and actually understand how everything works from A to Z.**

> Built for **total beginners** ("dummies welcome!") *and* **power users**: auto-detects your GPU & models, sets up a **zero-VRAM BM25 knowledge base (RAG)** in seconds, wraps direct CUDA `llama-server` inside a sleek **Go + Bubble Tea** dashboard TUI, and leaves every flag open for you to tweak in `config.json`.

![juthi Bubble Tea TUI Dashboard](docs/screenshots/tui-dashboard.png)

**[▶ Try the Interactive Browser Demo (GitHub Pages)](https://juthinikhil.github.io/juthi/)** — click through the TUI, toggle `RAG`/`OPS`, switch `20b`/`9b`, run `/setup`, `/guide`, and `/search` right in your browser before installing!

## New to Local AI? Read This First!
- **[A-to-Z Local AI Guide (Beginner-Friendly!)](docs/A_TO_Z_LOCAL_AI_GUIDE.md)** — plain-English answers to **everything**:
  - What `4B` / `9B` / `20B`, quantization, VRAM vs RAM, MoE, and context windows mean
  - Where & how to download LLMs (Ollama vs Hugging Face GGUF)
  - **`llama.cpp` vs Ollama vs LM Studio vs vLLM vs SGLang** — which server is for you
  - **RAG & Knowledge Bases** (BM25 vs embeddings, chunking, secret safety)
  - **Prompting vs RAG vs Fine-Tuning (LoRA/QLoRA)** — and when to actually fine-tune
  - How tool calling & agents work, plus a 10-step checklist and 1-line glossary
- **[Low-VRAM Architecture & Real Benchmarks](docs/LOW_VRAM_GUIDE.md)** — measured numbers on a 4 GB laptop GPU (what gave **+16.2%** *and* what hurt by **-30%**)

## Why `juthi`?
Most beginners hit the same wall with local AI: *"I only have a 4 GB GPU — big models are painfully slow or won't fit."*

`juthi` solves that **and teaches you how it works**:
- **Auto-detects your hardware & models** (`juthi setup`) and picks proven `llama-server` flags — explaining *why* in plain English.
- **Bypasses Ollama runtime overhead** while reusing your existing Ollama model blobs (**zero extra disk space**, no auto-eviction, no wasted 1 GB VRAM safety margin).
- **Real measured win:** **+16.2% faster generation** on `gpt-oss:20b` (20.9B MoE) on a 4 GB laptop GPU (`9.96 → 11.57 tok/s`), **~20× smaller prompt prefix** (`65–120` vs `1,600–2,100` tokens), and **<1 ms** knowledge-base search.
- **Zero-VRAM BM25 RAG** (`juthi kb add <folder>`): add docs, notes, code, or OpenWrt `/etc/config/*` router backups without wasting a single MB of VRAM on embeddings.
- **GUI-style Bubble Tea TUI:** rounded chat cards, live **VRAM & context bars**, toggleable sidebar, status pills (`RAG` / `OPS` / `TOOLS`), inline `y/n` bash confirmation, and one-key hotkeys.

---

## 3-Step Quick Start (Rookies Start Here!)

```bash
git clone https://github.com/juthinikhil/juthi.git
cd juthi
go build -ldflags="-s -w" -o ~/.local/bin/juthi ./cmd/juthi
juthi setup      # auto-detects GPU, RAM, CPU cores, Ollama models & KB folders
juthi            # launch the GUI-style TUI!
```

![juthi Guided Setup Wizard](docs/screenshots/setup.png)

Want to understand **why** big models work on low VRAM (and how to tweak your own flags)?
```bash
juthi guide
```
Or read the full deep dive: **[docs/LOW_VRAM_GUIDE.md](docs/LOW_VRAM_GUIDE.md)** (includes real benchmarks showing what helped *and* what hurt!).

![juthi guide — Low-VRAM Architecture Guide](docs/screenshots/guide.png)

---

## Requirements
- Go `1.22+`
- Docker container running `ollama` (with `llama-server` and your downloaded GGUF models)
- Optional: NVIDIA GPU + `nvidia-smi` (CPU-only mode works too!)

---

## Knowledge Base (RAG) in 10 Seconds
No JSON editing required:
```bash
juthi kb list                  # see indexed folders
juthi kb add ~/notes           # add docs/code & re-index in <0.5s
juthi kb remove ~/notes        # remove a folder
juthi search "docker caddy"    # instant BM25 lookup (<1 ms, 0 VRAM)
juthi rag-stats                # index size, files, chunks, terms
juthi --rag --ops              # chat with your KB + ops context enabled
```
The indexer automatically skips secrets (`.env`, SSH/TLS keys, `shadow`, `dropbear`, `node_modules`, build dirs) and redacts `password` / `secret` / `psk` / `token` values.

---

## Everyday CLI Usage
```bash
juthi                         # open GUI-style Bubble Tea TUI
juthi "your question"         # one-shot query
cat error.log | juthi "why?"  # pipe stdin directly into a prompt
juthi -f main.go "review"     # attach a file
juthi --temp 0.1 --max-tokens 1024 "..."
juthi --save debug "..."      # save turn as a session
juthi -r [name]               # resume last (or named) session
juthi sessions                # list saved sessions
juthi start [model] | stop | status
```

## TUI Hotkeys
| Key | Action |
|---|---|
| `Enter` / `Alt+Enter` | Send / newline |
| `Ctrl+B` | Toggle live dashboard sidebar (VRAM & CTX bars) |
| `Ctrl+R` | Toggle BM25 RAG auto-inject |
| `Ctrl+O` | Toggle `ops_context` |
| `Ctrl+T` | Cycle reasoning effort (`low` → `medium` → `high`) |
| `Ctrl+L` | Clear context |
| `↑` / `↓` | Prompt history |
| `PgUp` / `PgDn` | Scroll chat |
| `Ctrl+C` | Cancel active stream (or quit when idle) |

## Slash Commands
- **Model:** `/model <key>`, `/think off|low|med|high`, `/temp <0..2>`, `/max-tokens <N>`, `/show-think`
- **Context:** `/rag`, `/ops`, `/tools`, `/add <file>`, `/cd <dir>`, `/compact`, `/clear`, `/panel`
- **Sessions:** `/save [name]`, `/load <name>`, `/sessions`, `/export <file.md>`, `/copy`
- **System:** `/guide`, `/index`, `/search <q>`, `/yes`, `/status`, `/stop`, `/help`, `/quit`

---

## Power-User Tweaking
Everything lives in `~/.config/juthi/config.json` (see [`config.example.json`](config.example.json)). Add custom models, tune `--n-cpu-moe` / `-ngl` / `-t` / `-ctk` / `-c`, point `router_backup_dir` at OpenWrt backups, or customize `system_prompt` and `ops_context`.

## Project Layout
```
cmd/juthi/main.go        # CLI flags, subcommands, kb manager, stdin pipe
internal/config/         # ~/.config/juthi/config.json loader & saver
internal/setup/          # Guided setup wizard, hardware detection & guide
internal/engine/         # Direct llama-server lifecycle & VRAM reporting
internal/client/         # SSE streaming client & Harmony stream parser
internal/tools/          # read_file, write_file, edit_file, bash, search_kb
internal/rag/            # Pure-Go BM25 indexer, secret redaction & search
internal/session/        # JSON session save/load & Markdown export
internal/tui/            # Bubble Tea + Lipgloss dashboard TUI
docs/A_TO_Z_LOCAL_AI_GUIDE.md  # Complete beginner A-to-Z guide (LLMs, servers, RAG, fine-tuning)
docs/LOW_VRAM_GUIDE.md         # Architecture deep dive + real benchmarks
```

## License
[MIT](LICENSE)
