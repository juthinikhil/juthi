# Local AI From Zero to Hero (A-to-Z Dummy-Friendly Guide)

> **Never set up a local LLM before? Don't know the difference between Ollama, `llama.cpp`, SGLang, RAG, KB, and fine-tuning? Start right here.** Everything is explained in plain English with zero assumed knowledge.

---

## Quick Map: What Every Piece Actually Does

Think of running local AI like **building a kitchen**:

| AI Word | Kitchen Analogy | What It Actually Is |
|---|---|---|
| **LLM (Model)** | The Chef | The brain file (`.gguf` / weights) that predicts text and code |
| **Inference Server** (`llama.cpp`, Ollama, vLLM, SGLang) | The Kitchen & Stove | The program that loads the chef onto your GPU/RAM and serves answers |
| **CLI / TUI / UI** (`juthi`, Open WebUI) | The Waiter & Menu | What *you* talk to — sends prompts, streams answers, runs tools |
| **System Prompt** | House Rules | Short instructions given before every chat (*"be concise, edit minimally"*) |
| **Knowledge Base (KB)** | Your Recipe Binder | Your own folders of notes, docs, code, configs, PDFs |
| **RAG** | Open-Book Exam | Automatically finds the right pages from your KB and hands them to the model |
| **Tools / Agents** | Chef's Hands | Functions like `read_file`, `edit_file`, `bash`, `search_kb` the model can call |
| **Fine-Tuning (LoRA/QLoRA)** | Culinary School | Re-training the chef's weights permanently on your own examples |

---

## A. Understanding Model Sizes & Hardware (Without Getting Scammed)

### 1. What does `4B`, `9B`, `20B`, `70B` mean?
`B` = **Billion parameters** (tiny numbers inside the model).
- Bigger `B` generally = smarter, better reasoning, better coding.
- Bigger `B` also = **more memory (RAM/VRAM) needed** and slower speed on weak hardware.

### 2. What is **Quantization** (`FP16`, `Q8_0`, `Q4_K_M`, `MXFP4`, `IQ3`)?
Think of it like **image compression (RAW vs JPEG)**:
- **`FP16` (16-bit):** Full size, huge memory (~2 GB per 1B parameters → 20B needs ~40 GB!).
- **`Q8_0` (8-bit):** Half size, almost identical quality (~1 GB per 1B).
- **`Q4_K_M` / `MXFP4` (4-bit):** Quarter size, **sweet spot for home PCs** (~0.5–0.65 GB per 1B → 20B fits in ~13 GB!).
- **`IQ3` / `IQ2` (2–3-bit):** Extreme squeeze for giant models; noticeable quality drop if pushed too far.

### 3. Why **VRAM** matters more than RAM
- **VRAM (GPU memory):** Super fast (**200–1,000+ GB/s**). Everything that fits here flies.
- **System RAM (DDR4/DDR5):** Much larger (16–64 GB), slower (**25–90 GB/s**). Great for overflow, especially with **Sparse MoE** models.
- **SSD/Disk:** Way too slow for active inference (only for storing model files).

### 4. **Dense vs Sparse MoE** (The Low-VRAM Secret!)
- **Dense model (e.g. `qwen3.5:9b`):** Uses **ALL 9B** parameters on every single word. Heavy on 4 GB VRAM.
- **Sparse MoE — Mixture of Experts (e.g. `gpt-oss:20b`):** Has 20.9B total "experts", **but only activates ~3–4B per token**. You keep attention + context on your **small GPU** and park inactive experts in **system RAM** → **big brain at small-model speed!**

### 5. What is a **Context Window** (`4k`, `8k`, `16k`, `128k`)?
The model's **short-term working memory** (measured in **tokens** — roughly ¾ of an English word per token).
- Bigger context = remembers more code/chat, **but eats more VRAM/RAM** via the **KV Cache**.
- On 4–8 GB VRAM, **8k–16k** with **`q8_0` KV cache** + **Flash Attention (`-fa on`)** is the sweet spot.

---

## B. Where & How to Get an LLM (Step-by-Step)

### Easiest Way (Beginners): **Ollama**
1. Install Ollama (bare metal or Docker).
2. Download a model with one command:
   ```bash
   ollama pull gpt-oss:20b    # great 20B MoE if you have 16–24+ GB RAM + 4+ GB GPU
   ollama pull qwen3.5:9b     # strong dense 9B (tip: juthi strips its vision projector!)
   ollama pull qwen3.5:4b     # fast small model that fits nearly/fully in 4 GB VRAM
   ```
3. Run **`juthi setup`** — it reads Ollama's manifests automatically, finds the exact GGUF blob files, and writes your tuned `~/.config/juthi/config.json`.

### Direct Way (Power Users): **Hugging Face `.gguf` Files**
Browse Hugging Face for **`GGUF`** quantizations from trusted quantizers (e.g., **Unsloth**, **bartowski**, **ggml-org**):
- Pick **`Q4_K_M`** (balanced) or **`UD-Q4_K_XL`** (dynamic quant — higher bits on sensitive layers).
- Skip downloading the separate `mmproj-*.gguf` vision file if you only want text/coding (saves ~1 GB VRAM!).
- Point `blob_path` in `~/.config/juthi/config.json` straight at the downloaded `.gguf`.

### Which Model Size Fits *Your* Hardware?
| Your Hardware | Recommended Sweet Spot |
|---|---|
| **CPU-only, 8–16 GB RAM** | `3B–4B Q4_K_M` (fast), or `7B–9B Q4_K_M` (slower) |
| **4 GB VRAM + 16–24 GB RAM** | **20B MoE (`gpt-oss:20b`)** via `--n-cpu-moe` OR text-only `9B Q4_K_M` OR `4B` full GPU |
| **6–8 GB VRAM + 16–32 GB RAM** | `20B–30B MoE` with more GPU layers, or `8B–12B Q4_K_M` mostly on GPU |
| **12–16 GB VRAM** | `14B Q4_K_M` full GPU, or `20B–32B MoE` super fast |
| **24 GB+ VRAM** | `32B Q4_K_M` full GPU, or `70B` quantized hybrid |

---

## C. Inference Servers Explained (`llama.cpp` vs Ollama vs vLLM vs SGLang)

People get super confused by all the "server" names — here's the honest cheat sheet:

| Server | Best For | Low-VRAM Friendly? | Plain-English Summary |
|---|---|---|---|
| **`llama.cpp` (`llama-server`)** | Home PCs, 4–16 GB GPUs, laptops, hybrid CPU+GPU | **YES — #1 Best** | Bare-metal C++/CUDA/AVX2 engine for `.gguf` files. Tiny footprint, exact GPU/MoE/KV flags. **What `juthi` drives directly.** |
| **Ollama** | Easiest downloads & quick setup | Good (less tunable) | Friendly wrapper around `llama.cpp`. Awesome model manager (`ollama pull`), *but* conservative VRAM margins & auto-eviction make it slightly slower on tight GPUs. |
| **LM Studio** | Desktop GUI lovers (Windows/Mac) | Good | Pretty desktop app built on `llama.cpp` with clickable sliders. |
| **vLLM** | Production servers, many users at once, big GPUs (24–80 GB+) | No (GPU-heavy) | High-throughput batching server (PagedAttention) for serving 10–100+ simultaneous users on data-center GPUs. |
| **SGLang** | Fast structured output, multi-turn caching, big GPU servers | No (GPU-heavy) | Similar to vLLM with **RadixAttention** prefix caching and ultra-fast JSON/agent serving on serious GPUs (A100/H100/RTX 4090+). |
| **KTransformers / ExLlamaV2** | Niche extreme setups | Specialty | KTransformers pushes giant MoEs (like DeepSeek) across huge server RAM + GPU; ExLlamaV2 is blazing fast when models fit *fully* in VRAM. |

**Simple Rule:**
- **1 person on a laptop / 4–16 GB GPU / homelab server?** → **`llama.cpp` (`llama-server`)** + **`juthi`**!
- **100 users on H100s in the cloud?** → **vLLM** or **SGLang**!
- **Just want to download models easily?** → Keep **Ollama** for `ollama pull`, let **`juthi`** run `llama-server` directly on those blobs!

---

## D. RAG & Knowledge Base (KB) — Explained Like You're 5

LLMs **do not know your private files, server IPs, router configs, or today's code**. You don't need to re-train the model to teach it those!

### How RAG (Retrieval-Augmented Generation) Works
1. **Index (`juthi kb add ~/notes`):** Splits your files into small overlapping chunks (~45 lines each).
2. **Search (`juthi search "nginx port"`):** When you ask a question, finds the top 3–5 most relevant chunks in **< 1 ms**.
3. **Inject (`--rag` or `search_kb` tool):** Pastes *only* those tiny relevant chunks into the prompt before the LLM answers.

### **BM25 vs Vector Embeddings (Which Should a Beginner Use?)**
| Method | VRAM Needed | Setup | Best For |
|---|---:|---|---|
| **BM25 (built into `juthi`)** | **0 MB** | **Instant (`0.25s`)** | Exact code, function names, IPs, ports, router configs, CLI commands, markdown docs |
| **Vector Embeddings** (e.g. `nomic-embed-text` + Qdrant/Chroma) | ~300 MB–1 GB | Extra server/DB | Fuzzy meaning searches (*"that note about saving money"* when the word *"money"* isn't used) |

On a **low-VRAM PC**, start with **BM25** — keep 100% of your VRAM for the main LLM!

### Security Rule for KBs (Never Skip This!)
`juthi` automatically skips `.env`, SSH/TLS keys, `shadow`, `passwd`, `dropbear`, `auth.json`, `node_modules`, and build dirs — and redacts lines containing `password`, `secret`, `api_key`, `psk`, or `token` **before** indexing. Never intentionally feed real passwords or private keys into any LLM index.

---

## E. Prompting vs RAG vs Fine-Tuning (Don't Waste Money Training Too Early!)

Most beginners jump straight to *"how do I fine-tune a 20B model?"* — when **95% of the time you don't need fine-tuning at all!**

| What You Want | Right Tool | Time Needed | Hardware Needed |
|---|---|---|---|
| Teach the model **rules / persona / format** | **System Prompt** (`--system` or `config.json`) | 10 seconds | Nothing extra |
| Teach the model **your docs, code, configs, facts** | **RAG / Knowledge Base** (`juthi kb add`) | 1 second | **0 MB VRAM** |
| Make the model **inspect files & run commands** | **Tool Calling** (built into `juthi`) | Already works | Already works |
| Teach a **new writing style, niche language, or specialized output habit permanently** | **Fine-Tuning (LoRA / QLoRA)** | Hours | **16–48+ GB GPU** (use cloud!) |

### If You *Do* Want to Learn Fine-Tuning (LoRA / QLoRA)
1. **What LoRA is:** Instead of re-training all 9B/20B weights (impossible at home), **LoRA** freezes the model and trains tiny adapter layers (~1% of the size). **QLoRA** does that on a 4-bit quantized base model so it fits on a single 16–24 GB GPU.
2. **Where to train (for free or pennies):** Don't melt a 4 GB laptop GPU. Use **Google Colab (free T4 15 GB)**, **Kaggle**, or cheap rental GPUs (**RunPod / Vast.ai**) with **Unsloth** (2× faster, way less VRAM).
3. **Prepare data:** Usually 200–2,000 clean JSONL examples:
   ```json
   {"messages": [{"role": "user", "content": "..."}, {"role": "assistant", "content": "..."}]}
   ```
4. **Export back to your PC:** Merge the LoRA adapter → export to **`.gguf` (`Q4_K_M`)** → drop it into your machine → add it to `~/.config/juthi/config.json` → run it locally forever!

---

## F. How Tool Calling & Agents Actually Work

The LLM **cannot** touch your files or terminal on its own — it only generates text!
```
You: "What's in go.mod?"
  └─> LLM outputs:  read_file({"path": "go.mod"})
        └─> juthi runs read_file() on your computer
              └─> juthi sends the file text back to the LLM
                    └─> LLM reads it & replies to you!
```
Always keep confirmation prompts enabled for shell commands (`bash`) so a confused model can't accidentally run something destructive (only pass `--yes` when you fully trust the task).

---

## G. Your Complete A-to-Z Checklist (Zero to Running!)

1. **Check your hardware:** Know your GPU VRAM, RAM, and **physical** CPU cores (`juthi guide` detects this for you!).
2. **Install Docker + NVIDIA Container Toolkit** (for GPU acceleration) and pull **one** good model matching your VRAM/RAM table above (e.g. `ollama pull gpt-oss:20b` or `qwen3.5:9b` or `qwen3.5:4b`).
3. **Install Go `1.22+` and build `juthi`:**
   ```bash
   git clone https://github.com/juthinikhil/juthi.git && cd juthi
   go build -ldflags="-s -w" -o ~/.local/bin/juthi ./cmd/juthi
   ```
4. **Run the guided wizard:** `juthi setup` (auto-detects hardware, models, GGUF blobs, and flags!).
5. **Add your Knowledge Base:** `juthi kb add ~/notes ~/projects` (0 VRAM, secret-redacted!).
6. **Launch the TUI:** Run `juthi` (hit `Ctrl+R` for RAG, `Ctrl+B` for the live VRAM/CTX sidebar).
7. **Benchmark one tweak at a time:** Change `-t` (keep at physical cores!), `--n-cpu-moe`, `-c` (`8192` vs `16384`), or `-ctk`/`-ctv` (`q8_0` vs `q4_0`) in `~/.config/juthi/config.json` and watch the live **`tok/s`** readout!
8. **Optional — access remotely from phone/laptop:** Use **Tailscale** or **WireGuard** (never expose raw port `18080` or `11434` to the public internet!).
9. **Optional — watch laptop thermals:** On laptops, sustained CPU+GPU inference runs hot; keep vents clear and stick to physical core count (`-t 4` on 4c/8t).
10. **Optional — fine-tune later:** Only after RAG + system prompts + tool calling hit their limit, train a QLoRA adapter on Colab/Unsloth, export `.gguf`, and load it in `juthi`!

---

## H. 1-Line Glossary (Bookmark This!)
- **Token:** A small chunk of text (~¾ of a word) that LLMs read and generate.
- **tok/s:** Tokens per second — how fast words appear (10 tok/s ≈ comfortable fast reading speed!).
- **GGUF:** The standard single-file format used by `llama.cpp` / Ollama for quantized local models.
- **KV Cache:** Memory that stores previous tokens in the conversation so the model doesn't re-read everything from scratch every turn.
- **Flash Attention (`-fa on`):** Faster, lower-memory attention math — almost always keep ON.
- **`mmproj`:** Separate vision projector file for reading images; skip it on text-only tasks to save ~1 GB VRAM.
- **MoE (Mixture of Experts):** Big model where only a small slice activates per token — ideal for low-VRAM PCs with plenty of RAM.
- **Temperature (`--temp`):** Creativity dial (`0.0–0.2` for precise code/debugging, `0.6–0.8` for brainstorming).
- **Reasoning Effort (`--think`):** How long a reasoning model "thinks" before answering (`low`/`none` = fast, `high` = slower & deeper).
- **Prompt Prefix Caching:** Reusing the already-processed start of a conversation so follow-up turns answer much faster.
- **BM25:** Classic fast keyword-ranking algorithm used by search engines — powers `juthi`'s zero-VRAM RAG.
- **Embeddings:** Turning text into number vectors for meaning-based search (uses extra RAM/VRAM).
- **LoRA / QLoRA:** Cheap, small adapter training for fine-tuning models without huge GPU clusters.
- **MCP (Model Context Protocol):** Standard plugin protocol for connecting AI clients to external tools/data sources.

> For the exact measured hardware benchmarks behind `juthi`'s defaults, check **[LOW_VRAM_GUIDE.md](LOW_VRAM_GUIDE.md)**.
