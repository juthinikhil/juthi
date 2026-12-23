package rag

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestBuildLoadAndInvertedSearch(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	docsDir := filepath.Join(home, "docs")
	if err := os.MkdirAll(docsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(docsDir, "caddy.md"), []byte("homelab-caddy reverse proxy config for router.home\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(docsDir, "docker.md"), []byte("docker compose restart postgres and redis\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	idx, err := Build([]string{docsDir}, "")
	if err != nil {
		t.Fatalf("Build failed: %v", err)
	}
	if idx.Version != 2 {
		t.Fatalf("expected index version 2, got %d", idx.Version)
	}
	if len(idx.Postings) == 0 {
		t.Fatalf("expected populated inverted postings")
	}

	loaded, err := Load()
	if err != nil {
		t.Fatalf("Load gob failed: %v", err)
	}
	hits := loaded.Search("caddy reverse proxy", 3)
	if len(hits) == 0 || filepath.Base(hits[0].Chunk.Source) != "caddy.md" {
		t.Fatalf("unexpected search hits: %+v", hits)
	}
	if loaded.Chunks[0].TF != nil {
		t.Fatalf("expected nil per-chunk TF in gob v2")
	}
}

func TestLegacyJSONFallback(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	legacy := Index{
		Version:   1,
		FileCount: 1,
		AvgLen:    3,
		DF:        map[string]int{"openwrt": 1, "firewall": 1},
		Chunks: []Chunk{{
			Source:    "/tmp/router.conf",
			StartLine: 1,
			EndLine:   2,
			Text:      "openwrt firewall config",
			Len:       3,
			TF:        map[string]int{"openwrt": 1, "firewall": 1},
		}},
	}
	blob, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(legacyIndexPath(), blob, 0o644); err != nil {
		t.Fatal(err)
	}

	loaded, err := Load()
	if err != nil {
		t.Fatalf("Load legacy fallback failed: %v", err)
	}
	hits := loaded.Search("openwrt", 1)
	if len(hits) != 1 || hits[0].Chunk.Source != "/tmp/router.conf" {
		t.Fatalf("unexpected legacy search hits: %+v", hits)
	}
}
