package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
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

func TestP2EndToEndSubgraphExportWithSkillsPeerSyncDiffAdoptAndRollback(t *testing.T) {
	producerHome := setupHome(t)
	secret := "sk-proj-abcdefghijklmnopqrstuvwxyz1234567890"

	// Producer holds one domain-matching canonical skill and one unrelated skill,
	// plus a personal user-preferences skill that must never leak into domain bundles.
	writeFile := func(path, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeFile(filepath.Join(producerHome, "canonical", "global", "atomic-storage-writes", "SKILL.md"),
		"---\nname: atomic-storage-writes\ndescription: Stage storage writes safely.\n---\n\n# Atomic Storage Writes\n\n- Stage temp files beside the target and never leak "+secret+" from /Users/alice/private-repo/config.yaml.\n")
	writeFile(filepath.Join(producerHome, "canonical", "global", "user-preferences", "SKILL.md"),
		"---\nname: user-preferences\ndescription: Personal preferences.\n---\n\n- Personal storage note.\n")

	graphPath := filepath.Join(producerHome, "graph.json")
	writeFile(graphPath, `{
		"space_id": "engineering",
		"communities": [{"id": "c1", "name": "storage", "summary": "Atomic file writes in /Users/alice/private-repo"}],
		"crystals": [
			{"id": "cr1", "title": "Atomic File Writes", "space_id": "engineering", "unit_type": "procedure", "body": "Always stage writes to a temp file and atomically rename before replacing config."}
		]
	}`)

	bundleDir := filepath.Join(t.TempDir(), "storage-okf-bundle")
	expOut, _, err := runCLIForTest("--home", producerHome, "subgraph", "export",
		"--graph", graphPath,
		"--community", "storage",
		"--out", bundleDir,
		"--include-skills",
		"--adapters",
		"--json",
	)
	if err != nil {
		t.Fatalf("producer subgraph export failed: %v", err)
	}
	var expRes subgraph.ExportResult
	if err := json.Unmarshal([]byte(expOut), &expRes); err != nil {
		t.Fatalf("invalid export JSON: %v\n%s", err, expOut)
	}
	if expRes.Procedures != 1 || expRes.Skills != 1 {
		t.Fatalf("expected 1 procedure + 1 matching canonical skill (excluding user-preferences), got %+v", expRes)
	}
	// Verify zero secret or private path leakage across every written file and adapter file.
	for _, rel := range append(append([]string{}, expRes.FilesWritten...), expRes.AdapterFiles...) {
		raw, err := os.ReadFile(filepath.Join(bundleDir, rel))
		if err != nil {
			t.Fatalf("read exported %s: %v", rel, err)
		}
		if strings.Contains(string(raw), secret) || strings.Contains(string(raw), "/Users/alice/") {
			t.Fatalf("exported artifact %s leaked secret or private path:\n%s", rel, string(raw))
		}
	}

	// Clean peer machine: subscribe to the exported OKF bundle as role: benchmark, sync, diff, adopt, rollback.
	peerHome := setupHome(t)
	cfgPath := filepath.Join(peerHome, "config.yaml")
	cfgRaw, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	updatedCfg := strings.Replace(string(cfgRaw), "upstreams: []",
		"upstreams:\n  - name: peer-storage\n    type: okf\n    role: benchmark\n    path: "+bundleDir, 1)
	if err := os.WriteFile(cfgPath, []byte(updatedCfg), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, _, err := runCLIForTest("--home", peerHome, "sync"); err != nil {
		t.Fatalf("peer sync okf bundle failed: %v", err)
	}

	emptyGraph := filepath.Join(peerHome, "empty-graph.json")
	writeFile(emptyGraph, `{"space_id":"default","communities":[],"crystals":[],"bridges":[]}`)
	diffOut, _, err := runCLIForTest("--home", peerHome, "subgraph", "diff", bundleDir, "--graph", emptyGraph, "--json")
	if err != nil {
		t.Fatalf("peer subgraph diff failed: %v", err)
	}
	var diffRes subgraph.DiffReport
	if err := json.Unmarshal([]byte(diffOut), &diffRes); err != nil {
		t.Fatalf("invalid diff JSON: %v\n%s", err, diffOut)
	}
	if diffRes.PeerSkillsClean != 2 || len(diffRes.MissingProcedures) != 2 {
		t.Fatalf("expected 2 clean peer skills (1 procedure + 1 skill) surfaced as missing_procedures, got %+v", diffRes)
	}

	// Selectively adopt the peer canonical skill via <upstream>/<skill> shorthand, then roll back cleanly.
	if _, _, err := runCLIForTest("--home", peerHome, "adopt", "peer-storage/atomic-storage-writes"); err != nil {
		t.Fatalf("peer adopt shorthand failed: %v", err)
	}
	compiledSkill := filepath.Join(peerHome, "out", "claude", "skills", "atomic-storage-writes", "SKILL.md")
	if _, err := os.Stat(compiledSkill); err != nil {
		t.Fatalf("expected compiled peer skill at %s: %v", compiledSkill, err)
	}
	histEntries, err := os.ReadDir(filepath.Join(peerHome, "history"))
	if err != nil || len(histEntries) == 0 {
		t.Fatalf("expected rollback stamp in peer history/")
	}
	stamp := histEntries[len(histEntries)-1].Name()
	if _, _, err := runCLIForTest("--home", peerHome, "rollback", stamp); err != nil {
		t.Fatalf("peer rollback %s failed: %v", stamp, err)
	}
	if _, err := os.Stat(compiledSkill); !os.IsNotExist(err) {
		t.Fatalf("expected compiled peer skill removed after rollback, got %v", err)
	}
}
