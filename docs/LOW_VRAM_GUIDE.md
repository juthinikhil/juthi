# Low-VRAM High-Billion-Model Architecture Guide

This guide explains **why `juthi` is designed the way it is** — so even if you're brand new to local AI, you can run **9B–20B+ models** on a **4–8 GB GPU**, add your own **knowledge bases**, and tweak the flags yourself with confidence.

---

## The Big Idea (How a 20B Model Runs on a 4 GB GPU)

A normal 20B model needs ~13 GB at 4-bit quantization. Trying to cram all of it onto a 4 GB card fails or falls back to slow CPU execution. Instead, `juthi` uses **5 real engineering levers**:

```
┌──────────────────────────────────────────────────────┐
│              Your System AI Architecture             │
├──────────────────────────────────────────────────────┤
│  CLI / TUI (juthi, ~8 MB RAM, tiny ~65-120 tok sys)  │
│         │                         │                  │
│         ▼                         ▼                  │
│  Direct llama-server      BM25 RAG Index (0 VRAM!)   │
│  (NO Ollama wrapper)      (<1 ms, secret-redacted)   │
│         │                                            │
│   ┌─────┴───────────────┐                            │
│   ▼                     ▼                            │
│  4 GB GPU (VRAM)      System RAM (DDR4/DDR5)         │
│  • Attention layers   • Inactive MoE expert weights  │
│  • q8_0 KV cache        (--n-cpu-moe N)              │
│  • 1 pinned MoE layer                                │
└──────────────────────────────────────────────────────┘
```

### 1. Choose **Sparse MoE** Models First
A **Mixture of Experts (MoE)** model like `gpt-oss:20b` (20.9B total, MXFP4) only activates **a small fraction of its parameters per token**. Keeping attention + KV cache on GPU and inactive experts in system RAM gives you **20B-class quality at near-4B compute speed**.

### 2. Skip Ollama's Runtime Overhead (Reuse Its Blobs!)
Ollama is great for downloading models, *but* at runtime its default auto-fitter leaves conservative free-VRAM margins, loads unused vision projectors, and can silently evict your model when another app calls a smaller model. `juthi` runs the **same optimized CUDA `llama-server` binary directly** against your existing Ollama GGUF blobs — **zero duplicate disk space** and exact control over every flag.

### 3. Strip Unused Vision Projectors (`mmproj`)
Many modern models (like `qwen3.5:9b`) ship a ~900–1,150 MiB vision projector alongside the text model. On a 4 GB GPU, that eats **~25–30% of your entire VRAM** even during pure text coding. Loading only the text GGUF blob jumped GPU offload from **9/33 → 15/33 layers** and cut cold load time from **16.9s → 9.05s**.

### 4. Use **Zero-VRAM BM25 RAG** Instead of Vector Embeddings
Running an embedding model + vector DB eats precious RAM/VRAM and adds complexity. A pure-Go **BM25 keyword index**:
- Uses **0 MB VRAM**
- Indexes ~1,800 files (~3,000 chunks) in **~0.25 seconds**
- Searches in **< 1 ms**
- Is actually **better than embeddings** for exact code symbols, ports, IPs, config keys, and shell commands
- Automatically skips secrets (`.env`, SSH/TLS keys, `shadow`, `dropbear`, `node_modules`, build dirs) and redacts `password` / `secret` / `psk` / `token` values

### 5. Keep Prompts Tiny & Disable Wasted Thinking
Default coding agents often send **1,600–2,100 tokens** just to say `"hi"`, and many reasoning models default to verbose thinking even when you turn thinking "off" over the OpenAI `/v1` shim. `juthi` sends **~65–120 tokens** and explicitly controls reasoning effort (`low` for `gpt-oss`, `none` for Qwen).

---

## Real Benchmarks (4 GB Pascal GPU + 4c/8t CPU + 22 GB RAM)

These numbers were measured directly on a 2018-class laptop running **`gpt-oss:20b` (20.9B MoE, MXFP4, 16k context)**:

| Configuration | VRAM Used | Prompt Eval | Generation | vs Ollama Default |
|---|---:|---:|---:|---:|
| Ollama auto-fit (`q8_0`, `-t 4`) | 3,009 MiB | 182.8 tok/s | 9.96 tok/s | baseline |
| **`--n-cpu-moe 23 -t 4` (`q8_0`)** *(winner)* | **3,247 MiB** | **184.3 tok/s** | **11.57 tok/s** | **+16.2%** |
| `--cpu-moe -t 6` (`q8_0`) | 2,843 MiB | 184.2 tok/s | 11.40 tok/s | +14.5% |
| `--cpu-moe -t 4` (`q8_0`) | 2,843 MiB | 184.2 tok/s | 11.32 tok/s | +13.7% |
| `--n-cpu-moe 24 -t 4` (`q8_0`) | 2,843 MiB | 175.8 tok/s | 10.48 tok/s | +5.2% |
| `--cpu-moe -t 4 --spec-type ngram-simple` | 2,843 MiB | 180.6 tok/s | 9.39 tok/s | -5.7% |
| `--cpu-moe -t 8` (`q8_0`) | 2,843 MiB | 179.9 tok/s | 7.32 tok/s | **-26.5%** *(HT contention!)* |
| `--cpu-moe + q4_0 + --moe-cache-mib 600` | 3,337 MiB | 172.8 tok/s | 7.02 tok/s | **-29.5%** *(PCIe thrash!)* |

### 3 Surprises Beginners Should Know
1. **More CPU threads can be MUCH slower:** Using 8 hyperthreads instead of 4 physical cores dropped speed by **37%** (`11.6 → 7.3 tok/s`).
2. **Dynamic GPU MoE caching can hurt on older PCIe:** `--moe-cache-mib 600` thrashed over PCIe Gen3 and lost nearly **30%** speed. Pinning 1 static layer (`--n-cpu-moe 23`) won easily.
3. **System RAM bandwidth is the real ceiling:** For CPU-offloaded weights, DDR4 vs DDR5 / unified memory determines your max tok/s — don't expect 100 tok/s on 20B with laptop DDR4, and focus on **eliminating reloads + shrinking prompts + trimming wasted thinking**.

---

## Adding Your Own Knowledge Bases (No JSON Editing Needed)

```bash
juthi kb list                  # see what's indexed
juthi kb add ~/notes           # add markdown notes / wiki / configs
juthi kb add ~/my-project      # add a codebase
juthi kb remove ~/notes        # remove a folder
juthi search "docker caddy"    # verify hits in <1 ms (0 VRAM)
juthi --rag                    # start TUI with auto-injected RAG context
```

You can also attach any single file inside chat with `/add path/to/file`, or pipe logs straight in:
```bash
docker logs myapp --tail 50 | juthi "why is this crashing?"
```

---

## How to Tweak Your Own Hardware Safely

Run **`juthi setup`** first to auto-detect your hardware and Ollama models. Then edit `~/.config/juthi/config.json`:
- **Have 6–8 GB VRAM?** Lower `--n-cpu-moe` (e.g. `23 → 18 → 14`) one step at a time while checking `nvidia-smi` leaves ~500–800 MiB free.
- **Have 12+ GB VRAM?** Many 9B–14B models fit completely with `-ngl 99`.
- **Want longer context on tight RAM?** Drop `-c 16384` → `-c 8192` or switch `-ctk q8_0 -ctv q8_0` → `-ctk q4_0 -ctv q4_0`.
- **CPU-only PC?** Set `-ngl 0` and `-t <physical_cores>` (never hyperthread count!).
- **Adding a new model?** Add an entry to `models[]` in `config.json` with `harmony: true` only for `gpt-oss` Harmony models; leave `harmony: false` + `--jinja` for Qwen / Llama / Mistral / DeepSeek.
