package rag

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/gob"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode"

	"juthi/internal/config"
)

const (
	maxFileBytes  = 256 * 1024
	chunkLines    = 45
	chunkOverlap  = 6
	maxChunkChars = 1600
)

var skipDirs = map[string]bool{
	"node_modules":      true,
	".git":              true,
	"target":            true,
	".next":             true,
	".svelte-kit":       true,
	".nuxt":             true,
	".turbo":            true,
	".tmp":              true,
	"tmp":               true,
	"vendor":            true,
	"build":             true,
	"dist":              true,
	"dist-pages":        true,
	"__pycache__":       true,
	".cache":            true,
	"caddy-data":        true,
	"caddy-config":      true,
	"open-webui":        true,
	"ollama":            true,
	"uptime-kuma":       true,
	"blobs":             true,
	"manifests":         true,
	"coverage":          true,
	".venv":             true,
	"venv":              true,
	"test-results":      true,
	"playwright-report": true,
	".pytest_cache":     true,
	".mypy_cache":       true,
	".ruff_cache":       true,
	"llama.cpp":         true,
	"Strata":            true,
	"jllama":            true,
	"third_party":       true,
	"backups":           true,
	"router-backups":    true,
	"downloads":         true,
	"models":            true,
	"fixtures":          true,
	"history":           true,
	"logs":              true,
}

var allowExts = map[string]bool{
	".md": true, ".txt": true, ".sh": true, ".rs": true, ".go": true,
	".py": true, ".js": true, ".ts": true, ".tsx": true, ".jsx": true,
	".json": true, ".yaml": true, ".yml": true, ".toml": true, ".conf": true,
	".cfg": true, ".ini": true, ".sql": true, ".html": true, ".css": true,
	".mjs": true, ".cjs": true,
}

var stopwords = map[string]bool{
	"the": true, "and": true, "for": true, "with": true, "that": true, "this": true,
	"from": true, "are": true, "was": true, "were": true, "have": true, "has": true,
	"had": true, "what": true, "which": true, "who": true, "how": true, "why": true,
	"when": true, "where": true, "can": true, "will": true, "would": true, "could": true,
	"should": true, "does": true, "did": true, "not": true, "but": true, "into": true,
	"onto": true, "about": true, "your": true, "our": true, "their": true, "there": true,
	"here": true, "any": true, "all": true, "you": true, "use": true, "using": true,
	"used": true, "runs": true, "running": true,
}

type Posting struct {
	ChunkID int
	TF      int
}

type Chunk struct {
	Source    string         `json:"source"`
	StartLine int            `json:"start_line"`
	EndLine   int            `json:"end_line"`
	Text      string         `json:"text"`
	Len       int            `json:"len"`
	TF        map[string]int `json:"tf,omitempty"`
}

type Index struct {
	Version   int                  `json:"version"`
	FileCount int                  `json:"file_count"`
	AvgLen    float64              `json:"avg_len"`
	DF        map[string]int       `json:"df"`
	Chunks    []Chunk              `json:"chunks"`
	Postings  map[string][]Posting `json:"-"`
}

type Hit struct {
	Score float64
	Chunk Chunk
}

func IndexPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ".juthi_rag.gob"
	}
	return filepath.Join(home, ".juthi_rag.gob")
}

func legacyIndexPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ".juthi_rag.json"
	}
	return filepath.Join(home, ".juthi_rag.json")
}

func DefaultPaths(app config.Config) []string {
	home, err := os.UserHomeDir()
	if err != nil {
		home = "."
	}
	var out []string
	for _, p := range app.RagPaths {
		if _, err := os.Stat(p); err == nil {
			out = append(out, p)
		}
	}
	if app.IncludeTopSh {
		if entries, err := os.ReadDir(home); err == nil {
			for _, e := range entries {
				if !e.IsDir() && strings.HasSuffix(e.Name(), ".sh") {
					out = append(out, filepath.Join(home, e.Name()))
				}
			}
		}
	}
	sort.Strings(out)
	return out
}

func isSensitive(name string) bool {
	l := strings.ToLower(name)
	if l == ".env.example" || strings.HasSuffix(l, ".example") {
		return false
	}
	return l == ".env" || strings.HasPrefix(l, ".env.") ||
		l == "auth.json" || l == "shadow" || l == "passwd" || l == "gshadow" ||
		strings.HasPrefix(l, "id_rsa") || strings.HasPrefix(l, "id_ed25519") ||
		strings.Contains(l, "secret") || strings.Contains(l, "credential") ||
		strings.Contains(l, "dropbear") || strings.Contains(l, "private_key") ||
		strings.Contains(l, ".bak") || strings.HasSuffix(l, ".pem") ||
		strings.HasSuffix(l, ".key") || strings.HasSuffix(l, ".psk") ||
		strings.HasSuffix(l, ".crt") || strings.HasSuffix(l, ".db") ||
		strings.HasSuffix(l, ".db-wal") || strings.HasSuffix(l, ".db-shm")
}

func shouldIndexFile(path string) bool {
	name := filepath.Base(path)
	if isSensitive(name) {
		return false
	}
	l := strings.ToLower(name)
	if l == "package-lock.json" || l == "cargo.lock" || l == "go.sum" ||
		l == "pnpm-lock.yaml" || l == "yarn.lock" ||
		strings.Contains(l, ".min.") || strings.HasSuffix(l, ".apk-new") {
		return false
	}
	switch name {
	case "Caddyfile", "Dockerfile", "Makefile", "docker-compose.yml", "AGENTS.md", "README.md":
		return true
	}
	return allowExts[strings.ToLower(filepath.Ext(name))]
}

func redactLine(line string) string {
	l := strings.ToLower(line)
	for _, k := range []string{
		"option key ", "option password ", "option psk ", "option secret ",
		"option token ", "option private_key ", "option preshared_key ",
		"password=", "secret=", "api_key=", "apikey=", "webui_secret_key=",
	} {
		if pos := strings.Index(l, k); pos >= 0 {
			return line[:pos+len(k)] + "[REDACTED]"
		}
	}
	for _, k := range []string{`"password":`, `"secret":`, `"api_key":`, `"apikey":`, `"token":`, `"private_key":`} {
		if pos := strings.Index(l, k); pos >= 0 {
			return line[:pos+len(k)] + ` "[REDACTED]"`
		}
	}
	return line
}

func Tokenize(text string) []string {
	var out []string
	var buf strings.Builder
	flush := func() {
		if buf.Len() == 0 {
			return
		}
		raw := strings.Trim(buf.String(), ".-_")
		buf.Reset()
		if len(raw) < 2 || stopwords[raw] {
			return
		}
		out = append(out, raw)
		if strings.ContainsAny(raw, "-_") {
			parts := strings.FieldsFunc(raw, func(r rune) bool { return r == '-' || r == '_' })
			for _, p := range parts {
				if len(p) >= 2 && p != raw && !stopwords[p] {
					out = append(out, p)
				}
			}
		}
	}
	for _, r := range strings.ToLower(text) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '-' || r == '.' {
			buf.WriteRune(r)
		} else {
			flush()
		}
	}
	flush()
	return out
}

func chunkText(source, raw string, chunks *[]Chunk, df map[string]int) {
	rawLines := strings.Split(raw, "\n")
	lines := make([]string, len(rawLines))
	for i, l := range rawLines {
		lines[i] = redactLine(l)
	}
	step := chunkLines - chunkOverlap
	for start := 0; start < len(lines); start += step {
		end := start + chunkLines
		if end > len(lines) {
			end = len(lines)
		}
		text := strings.Join(lines[start:end], "\n")
		if len(text) > maxChunkChars {
			text = text[:maxChunkChars]
		}
		tokens := Tokenize(source + "\n" + text)
		if len(tokens) > 0 {
			tf := make(map[string]int, len(tokens)/2)
			seen := make(map[string]bool)
			for _, t := range tokens {
				tf[t]++
				if !seen[t] {
					df[t]++
					seen[t] = true
				}
			}
			*chunks = append(*chunks, Chunk{
				Source:    source,
				StartLine: start + 1,
				EndLine:   end,
				Text:      text,
				Len:       len(tokens),
				TF:        tf,
			})
		}
		if end == len(lines) {
			break
		}
	}
}

func indexLatestRouterBackup(backupDir string, chunks *[]Chunk, df map[string]int) int {
	if backupDir == "" {
		return 0
	}
	entries, err := os.ReadDir(backupDir)
	if err != nil {
		return 0
	}
	type tb struct {
		path string
		mod  int64
	}
	var tbs []tb
	for _, e := range entries {
		if !e.IsDir() && strings.HasPrefix(e.Name(), "openwrt-backup-") && strings.HasSuffix(e.Name(), ".tar.gz") {
			info, err := e.Info()
			if err != nil {
				continue
			}
			tbs = append(tbs, tb{path: filepath.Join(backupDir, e.Name()), mod: info.ModTime().UnixNano()})
		}
	}
	if len(tbs) == 0 {
		return 0
	}
	sort.Slice(tbs, func(i, j int) bool { return tbs[i].mod > tbs[j].mod })
	latest := tbs[0].path
	base := filepath.Base(latest)

	f, err := os.Open(latest)
	if err != nil {
		return 0
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return 0
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	count := 0
	for {
		hdr, err := tr.Next()
		if err == io.EOF || err != nil {
			break
		}
		clean := strings.TrimPrefix(hdr.Name, "./")
		if hdr.Typeflag != tar.TypeReg || !strings.HasPrefix(clean, "etc/config/") {
			continue
		}
		fname := filepath.Base(clean)
		if isSensitive(fname) || strings.HasSuffix(fname, ".apk-new") {
			continue
		}
		data, err := io.ReadAll(io.LimitReader(tr, maxFileBytes))
		if err != nil {
			continue
		}
		chunkText(fmt.Sprintf("router:%s:/%s", base, clean), string(data), chunks, df)
		count++
	}
	return count
}

func Build(paths []string, routerBackupDir string) (*Index, error) {
	seenFiles := map[string]bool{}
	var files []string
	for _, root := range paths {
		info, err := os.Stat(root)
		if err != nil {
			continue
		}
		if !info.IsDir() {
			if shouldIndexFile(root) && !seenFiles[root] {
				seenFiles[root] = true
				files = append(files, root)
			}
			continue
		}
		_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.IsDir() {
				if skipDirs[d.Name()] {
					return filepath.SkipDir
				}
				return nil
			}
			if shouldIndexFile(p) && !seenFiles[p] {
				fi, err := d.Info()
				if err == nil && fi.Size() > 0 && fi.Size() <= maxFileBytes {
					seenFiles[p] = true
					files = append(files, p)
				}
			}
			return nil
		})
	}
	sort.Strings(files)

	var chunks []Chunk
	df := map[string]int{}
	fileCount := 0
	for _, p := range files {
		data, err := os.ReadFile(p)
		if err != nil || bytesHasNull(data) {
			continue
		}
		chunkText(p, string(data), &chunks, df)
		fileCount++
	}
	if routerBackupDir != "" {
		fileCount += indexLatestRouterBackup(routerBackupDir, &chunks, df)
	}

	totalLen := 0
	for _, c := range chunks {
		totalLen += c.Len
	}
	avg := 1.0
	if len(chunks) > 0 {
		avg = float64(totalLen) / float64(len(chunks))
	}

	postings := make(map[string][]Posting, len(df))
	for id := range chunks {
		for term, tf := range chunks[id].TF {
			postings[term] = append(postings[term], Posting{ChunkID: id, TF: tf})
		}
		// Drop per-chunk TF maps before saving: Postings stores everything Search needs.
		chunks[id].TF = nil
	}

	idx := &Index{
		Version:   2,
		FileCount: fileCount,
		AvgLen:    avg,
		DF:        df,
		Chunks:    chunks,
		Postings:  postings,
	}
	outPath := IndexPath()
	f, err := os.Create(outPath)
	if err != nil {
		return nil, err
	}
	if err := gob.NewEncoder(f).Encode(idx); err != nil {
		_ = f.Close()
		return nil, err
	}
	if err := f.Close(); err != nil {
		return nil, err
	}
	return idx, nil
}

func bytesHasNull(b []byte) bool {
	return bytes.IndexByte(b, 0) >= 0
}

func (idx *Index) ensurePostings() {
	if len(idx.Postings) > 0 || len(idx.Chunks) == 0 {
		return
	}
	postings := make(map[string][]Posting, len(idx.DF))
	for id := range idx.Chunks {
		for term, tf := range idx.Chunks[id].TF {
			postings[term] = append(postings[term], Posting{ChunkID: id, TF: tf})
		}
		idx.Chunks[id].TF = nil
	}
	idx.Postings = postings
}

func Load() (*Index, error) {
	p := IndexPath()
	if f, err := os.Open(p); err == nil {
		defer f.Close()
		var idx Index
		if err := gob.NewDecoder(f).Decode(&idx); err != nil {
			return nil, fmt.Errorf("invalid RAG gob index %s: %w", p, err)
		}
		idx.ensurePostings()
		return &idx, nil
	}

	// Fallback: load legacy JSON index and build inverted postings in memory.
	lp := legacyIndexPath()
	data, err := os.ReadFile(lp)
	if err != nil {
		return nil, fmt.Errorf("RAG index not found at %s (run `juthi index`)", p)
	}
	var idx Index
	if err := json.Unmarshal(data, &idx); err != nil {
		return nil, fmt.Errorf("invalid RAG index: %w", err)
	}
	idx.ensurePostings()
	return &idx, nil
}

func (idx *Index) Search(query string, topK int) []Hit {
	if idx == nil || len(idx.Chunks) == 0 {
		return nil
	}
	idx.ensurePostings()
	qTokens := Tokenize(query)
	if len(qTokens) == 0 {
		return nil
	}
	seenQ := map[string]bool{}
	var uniq []string
	for _, t := range qTokens {
		if !seenQ[t] {
			seenQ[t] = true
			uniq = append(uniq, t)
		}
	}

	n := float64(len(idx.Chunks))
	const k1, b = 1.5, 0.75
	scores := map[int]float64{}
	for _, term := range uniq {
		plist := idx.Postings[term]
		if len(plist) == 0 {
			continue
		}
		df := float64(idx.DF[term])
		if df == 0 {
			df = float64(len(plist))
		}
		idf := math.Log((n-df+0.5)/(df+0.5) + 1.0)
		for _, p := range plist {
			dl := float64(idx.Chunks[p.ChunkID].Len)
			tf := float64(p.TF)
			scores[p.ChunkID] += idf * (tf * (k1 + 1.0)) / (tf + k1*(1.0-b+b*(dl/idx.AvgLen)))
		}
	}
	if len(scores) == 0 {
		return nil
	}

	scored := make([]Hit, 0, len(scores))
	for id, score := range scores {
		ch := idx.Chunks[id]
		boost := 1.0
		if strings.Contains(ch.Source, "/ai-knowledge/") ||
			strings.HasPrefix(ch.Source, "router:") ||
			strings.Contains(ch.Source, "/homelab-stack/") {
			boost = 1.35
		}
		scored = append(scored, Hit{Score: score * boost, Chunk: ch})
	}

	sort.Slice(scored, func(i, j int) bool { return scored[i].Score > scored[j].Score })

	// Source diversity: max 1 chunk per file first
	var out, overflow []Hit
	seenSrc := map[string]bool{}
	for _, h := range scored {
		if !seenSrc[h.Chunk.Source] {
			seenSrc[h.Chunk.Source] = true
			out = append(out, h)
			if len(out) >= topK {
				return out
			}
		} else {
			overflow = append(overflow, h)
		}
	}
	for _, h := range overflow {
		if len(out) >= topK {
			break
		}
		out = append(out, h)
	}
	return out
}

func FormatHits(hits []Hit) string {
	if len(hits) == 0 {
		return "No matching chunks found."
	}
	var sb strings.Builder
	for i, h := range hits {
		fmt.Fprintf(&sb, "[%d] %s (L%d-L%d, score=%.2f)\n%s\n\n",
			i+1, h.Chunk.Source, h.Chunk.StartLine, h.Chunk.EndLine, h.Score, h.Chunk.Text)
	}
	return sb.String()
}
