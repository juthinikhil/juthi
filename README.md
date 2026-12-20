# juthi

A fast, self-contained **Go + Bubble Tea** AI CLI and dashboard TUI for driving **local `llama-server` models directly on low-VRAM GPUs** (no Ollama wrapper overhead), with built-in **zero-VRAM BM25 RAG**, tool calling, session persistence, and piped `stdin` support.

## Highlights
- **Direct CUDA `llama-server` launcher:** Reuses existing Ollama model blobs inside your container, unloads competing Ollama models automatically, and applies exact per-model GPU/MoE flags from `config.json`.
- **GUI-style Bubble Tea TUI:** Rounded chat pane, styled message cards, top status pills (`RAG` / `OPS` / `TOOLS` / `AUTO-Y`), inline `y/n` bash confirmation bar, and a toggleable live dashboard sidebar with **VRAM & context bars** (auto-hides on narrow terminals `< 96` cols).
- **Zero-VRAM pure-Go BM25 RAG:** Indexes docs, code, configs, and (optionally) non-secret OpenWrt `/etc/config/*` backups in `< 0.3s` with `< 1 ms` queries. Automatically skips `.env`, SSH/TLS keys, `shadow`, `node_modules`, build dirs, and redacts password/secret/psk values.
- **Harmony & Jinja streaming:** Native SSE streaming with a built-in `gpt-oss` Harmony parser (`analysis` reasoning hidden or dimmed, `final` streamed live, native tool-call extraction) alongside standard Jinja tool-calling models.
- **Unix-friendly one-shot & sessions:** Pipe logs/diffs straight in (`cat err.log | juthi "fix?"`), attach files (`-f`), save/resume sessions (`-r`), and export Markdown.

## Requirements
- Go `1.22+` (built with `go1.27.5`)
- Docker container running `ollama` (with `llama-server` and your GGUF blobs)
- Optional: `nvidia-smi` for live VRAM display

## Install
```bash
git clone <your-repo-url> juthi
cd juthi
go build -ldflags="-s -w" -o ~/.local/bin/juthi ./cmd/juthi
```

## Configure
Generate a starter config:
```bash
juthi init
```
This creates `~/.config/juthi/config.json` (see [`config.example.json`](config.example.json) for a multi-model example). Customize:
- `container`, `port`, `ollama_url`, `backend_path`, `ld_library_path`, `llama_server_bin`
- `models`: add any model preset with its `key`, `id`, `blob_path`, `default_think`, `harmony`, and exact `llama-server` `args`
- `rag_paths`, `include_top_sh`, and optional `router_backup_dir` (indexes only `/etc/config/*` from the newest `openwrt-backup-*.tar.gz`)
- `system_prompt` and optional `ops_context` (injected only with `--ops` or `Ctrl+O`)

## Usage
```bash
juthi                         # launch GUI-style Bubble Tea TUI
juthi "your question"         # one-shot query
cat error.log | juthi "why?"  # pipe stdin directly into a prompt
juthi -f main.go "review"     # attach a file
juthi --rag --ops             # TUI with BM25 RAG + ops_context enabled
juthi --temp 0.1 --max-tokens 1024 "..."
juthi --save debug "..."      # save turn as a session
juthi -r [name]               # resume last (or named) session
juthi sessions                # list saved sessions
juthi index [paths...]        # build BM25 RAG index
juthi search "query"          # instant BM25 search (<1 ms)
juthi rag-stats               # index size, files, chunks, terms
juthi start [model] | stop | status
```

## TUI Hotkeys
| Key | Action |
|---|---|
| `Enter` / `Alt+Enter` | Send / newline |
| `Ctrl+B` | Toggle live dashboard sidebar |
| `Ctrl+R` | Toggle BM25 RAG auto-inject |
| `Ctrl+O` | Toggle `ops_context` |
| `Ctrl+T` | Cycle reasoning effort (`low` → `medium` → `high`) |
| `Ctrl+L` | Clear context |
| `↑` / `↓` | Input history |
| `PgUp` / `PgDn` | Scroll chat |
| `Ctrl+C` | Cancel active stream (or quit when idle) |

## Slash Commands
- **Model:** `/model <key>`, `/think off|low|med|high`, `/temp <0..2>`, `/max-tokens <N>`, `/show-think`
- **Context:** `/rag`, `/ops`, `/tools`, `/add <file>`, `/cd <dir>`, `/compact`, `/clear`, `/panel`
- **Sessions:** `/save [name]`, `/load <name>`, `/sessions`, `/export <file.md>`, `/copy`
- **System:** `/index`, `/search <q>`, `/yes`, `/status`, `/stop`, `/help`, `/quit`

## Project Layout
```
cmd/juthi/main.go        # CLI flags, subcommands, stdin pipe, one-shot runner
internal/config/         # ~/.config/juthi/config.json loader & defaults
internal/engine/         # Direct llama-server lifecycle & VRAM reporting
internal/client/         # SSE streaming client & Harmony stream parser
internal/tools/          # read_file, write_file, edit_file, bash, search_kb
internal/rag/            # Pure-Go BM25 indexer, secret redaction & search
internal/session/        # JSON session save/load & Markdown export
internal/tui/            # Bubble Tea + Lipgloss dashboard TUI
```

## License
[MIT](LICENSE)
