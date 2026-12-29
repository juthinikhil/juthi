package tools

import (
	"fmt"
	"strings"
	"testing"
)

func TestCompactOutput(t *testing.T) {
	raw := "\x1b[32mok\x1b[0m\n\n\nlineA\nlineA\nlineA\nlineB\n"
	got := compactOutput(raw, 200)
	if strings.Contains(got, "\x1b[") {
		t.Fatalf("expected ANSI stripped, got %q", got)
	}
	if !strings.Contains(got, "repeated 2 more time(s)") {
		t.Fatalf("expected repeat collapse, got %q", got)
	}
	var sb strings.Builder
	for i := 0; i < 200; i++ {
		fmt.Fprintf(&sb, "unique output line %04d with some diagnostic payload\n", i)
	}
	big := sb.String()
	comp := compactOutput(big, 500)
	if !strings.Contains(comp, "[compact: omitted") || len(comp) >= len(big) {
		t.Fatalf("expected compaction of big output, len=%d", len(comp))
	}
}
