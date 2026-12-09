package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/johnwangggg/memory-collider/internal/subgraph"
)

func TestSubgraphExportAndDiffCLI(t *testing.T) {
	home := setupHome(t)
	graphPath := filepath.Join(home, "graph.json")
	graphJSON := `{
		"space_id": "engineering",
		"communities": [{"id": "c1", "name": "storage", "summary": "Atomic file writes"}],
		"crystals": [
			{"id": "cr1", "title": "Atomic File Writes", "space_id": "engineering", "unit_type": "procedure", "body": "Always stage writes to a temp file and atomically rename."}
		]
	}`
	if err := os.WriteFile(graphPath, []byte(graphJSON), 0o600); err != nil {
		t.Fatal(err)
	}

	outDir := filepath.Join(home, "exported-okf")
	stdout, _, err := runCLIForTest("--home", home, "subgraph", "export",
		"--graph", graphPath,
		"--community", "storage",
		"--out", outDir,
		"--adapters",
		"--json",
	)
	if err != nil {
		t.Fatalf("subgraph export failed: %v", err)
	}
	var expRes subgraph.ExportResult
	if err := json.Unmarshal([]byte(stdout), &expRes); err != nil {
		t.Fatalf("invalid export JSON: %v\n%s", err, stdout)
	}
	if expRes.Procedures != 1 || len(expRes.AdapterFiles) < 3 {
		t.Fatalf("unexpected export result: %+v", expRes)
	}

	// Diff the exported bundle back against the same local graph -> already_covered!
	diffOut, _, err := runCLIForTest("--home", home, "subgraph", "diff", outDir, "--graph", graphPath, "--json")
	if err != nil {
		t.Fatalf("subgraph diff failed: %v", err)
	}
	var diffRes subgraph.DiffReport
	if err := json.Unmarshal([]byte(diffOut), &diffRes); err != nil {
		t.Fatalf("invalid diff JSON: %v\n%s", err, diffOut)
	}
	if len(diffRes.AlreadyCovered) != 1 {
		t.Fatalf("expected 1 already_covered procedure on self-diff, got %+v", diffRes)
	}
}
