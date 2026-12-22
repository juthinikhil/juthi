#!/usr/bin/env python3
"""Benchmark the direct llama-server engine the way juthi talks to it.

Usage: python3 scripts/bench.py <label>
Writes /tmp/juthi-bench-<label>.json and prints a summary.

Tests (all via /v1/chat/completions SSE, cache_prompt=true, like juthi):
  prefill  ~1900-token prompt, 16-token reply  -> prompt tok/s
  gen      short prompt, up to 400 tokens      -> generation tok/s
  cache    same long prefix, new suffix        -> KV-cache reuse
"""
import json
import subprocess
import sys
import time
import urllib.request

CONTAINER = "ollama"
PORT = 18080
MODEL = "gpt-oss:20b"

SYSTEM = (
    "You are juthi, a concise local coding and homelab assistant. Be direct, "
    "minimal, and accurate. Use tools when inspecting or editing files. Prefer "
    "targeted edits over rewriting whole files."
)

PARAGRAPH = (
    "The juthi server runs Caddy on port 80 as a reverse proxy, AdGuard Home "
    "in Docker for DNS filtering on ports 53 and 8053, server-control on port "
    "5005, uptime-kuma on port 3001, code-server on port 8443, and the Ollama "
    "API on port 11434. The school-os-enterprise stack serves port 3300 and "
    "talks to a MariaDB database. Backups of the OpenWrt router configuration "
    "are stored under router-backups and indexed by the BM25 knowledge base. "
)
LONGTEXT = (PARAGRAPH * 20).strip()


def endpoint() -> str:
    ip = subprocess.check_output(
        ["docker", "inspect", "-f",
         "{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}", CONTAINER],
        text=True,
    ).strip()
    return f"http://{ip}:{PORT}"


def chat(ep: str, user: str, max_tokens: int, messages: list | None = None) -> dict:
    payload = {
        "model": MODEL,
        "messages": messages if messages is not None else [
            {"role": "system", "content": SYSTEM},
            {"role": "user", "content": user},
        ],
        "stream": True,
        "stream_options": {"include_usage": True},
        "cache_prompt": True,
        "max_tokens": max_tokens,
        "temperature": 0.0,
        "reasoning_effort": "low",
    }
    req = urllib.request.Request(
        ep + "/v1/chat/completions",
        data=json.dumps(payload).encode(),
        headers={"Content-Type": "application/json"},
    )
    t0 = time.perf_counter()
    ttft = None
    usage = None
    timings = None
    with urllib.request.urlopen(req, timeout=600) as resp:
        for raw in resp:
            line = raw.decode().strip()
            if not line.startswith("data:"):
                continue
            data = line[5:].strip()
            if data == "[DONE]":
                break
            try:
                chunk = json.loads(data)
            except json.JSONDecodeError:
                continue
            if chunk.get("usage"):
                usage = chunk["usage"]
            if chunk.get("timings"):
                timings = chunk["timings"]
            for ch in chunk.get("choices", []):
                if ch.get("delta", {}).get("content") and ttft is None:
                    ttft = time.perf_counter() - t0
    return {
        "elapsed_s": round(time.perf_counter() - t0, 3),
        "ttft_s": round(ttft, 3) if ttft is not None else None,
        "usage": usage,
        "timings": timings,
    }


def main() -> None:
    label = sys.argv[1] if len(sys.argv) > 1 else "run"
    ep = endpoint()
    results = {"label": label, "endpoint": ep, "model": MODEL}

    print(f"== {label} @ {ep} ==")

    r = chat(ep, LONGTEXT + "\n\nReply with the single word: done", 16)
    results["prefill"] = r
    t = r["timings"] or {}
    print(f"prefill: prompt={r['usage']['prompt_tokens']} tok "
          f"@ {t.get('prompt_per_second', 0):.1f} tok/s | ttft={r['ttft_s']}s")

    r = chat(ep, "Write a detailed 250-word explanation of how Mixture-of-Experts "
                 "language models route tokens to expert subnetworks, and why this "
                 "reduces compute per token.", 400)
    results["gen"] = r
    t = r["timings"] or {}
    print(f"gen:     out={r['usage']['completion_tokens']} tok "
          f"@ {t.get('predicted_per_second', 0):.2f} tok/s | elapsed={r['elapsed_s']}s")

    r = chat(ep, LONGTEXT + "\n\nName three services mentioned above.", 64)
    results["cache"] = r
    t = r["timings"] or {}
    print(f"cache:   prompt={r['usage']['prompt_tokens']} tok "
          f"@ {t.get('prompt_per_second', 0):.1f} tok/s | ttft={r['ttft_s']}s "
          f"| timings={json.dumps(t)}")

    msgs = [
        {"role": "system", "content": SYSTEM},
        {"role": "user", "content": LONGTEXT + "\n\nReply with the single word: done"},
    ]
    chat(ep, "", 16, messages=msgs)
    msgs.append({"role": "assistant", "content": "done"})
    msgs.append({"role": "user", "content": "Now name three services mentioned above."})
    r = chat(ep, "", 64, messages=msgs)
    results["multiturn"] = r
    t = r["timings"] or {}
    print(f"multiturn: cache_n={t.get('cache_n')} prompt_n={t.get('prompt_n')} "
          f"@ {t.get('prompt_per_second', 0):.1f} tok/s | ttft={r['ttft_s']}s")

    out = f"/tmp/juthi-bench-{label}.json"
    with open(out, "w") as f:
        json.dump(results, f, indent=2)
    print(f"saved {out}")


if __name__ == "__main__":
    main()
