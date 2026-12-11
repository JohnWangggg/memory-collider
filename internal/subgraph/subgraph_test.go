package subgraph

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/johnwangggg/memory-collider/internal/llm"
	"github.com/johnwangggg/memory-collider/internal/mem"
	"github.com/johnwangggg/memory-collider/internal/skill"
	"github.com/johnwangggg/memory-collider/internal/upstream"
)

func TestExportRoundTripOKFAndAdapters(t *testing.T) {
	outDir := filepath.Join(t.TempDir(), "bundle")
	secret := "sk-proj-abcdefghijklmnopqrstuvwxyz1234567890"
	snap := mem.GraphSnapshot{
		SpaceID: "distributed-systems",
		Communities: []mem.Community{
			{
				ID:         "comm-reliability",
				Name:       "reliability-patterns",
				Summary:    "Atomic config mutations and idempotent retries discovered in /Users/alice/private-repo.",
				KeyMembers: []string{"atomic-write", "idempotent-retry"},
			},
		},
		Crystals: []mem.Crystal{
			{
				ID:         "crys-1",
				Title:      "Atomic Config Writes",
				SpaceID:    "distributed-systems",
				UnitType:   "procedure",
				Importance: 0.9,
				Body:       "Stage writes to a temp file and atomically rename. Never leak " + secret + " from /Users/alice/private-repo/config.yaml.",
			},
			{
				ID:         "crys-2",
				Title:      "Idempotent Webhook Retries",
				SpaceID:    "distributed-systems",
				UnitType:   "procedure",
				Importance: 0.85,
				Body:       "Attach deterministic idempotency keys to webhook deliveries and deduplicate on receipt.",
			},
			{
				ID:       "crys-3",
				Title:    "CAP Tradeoff Note",
				SpaceID:  "distributed-systems",
				UnitType: "concept",
				Body:     "Background architectural context on partition tolerance.",
			},
		},
	}

	res, err := Export(snap, ExportOptions{
		Community:     "reliability-patterns",
		OutDir:        outDir,
		Adapters:      true,
		KnownProjects: []string{"private-repo"},
	})
	if err != nil {
		t.Fatalf("Export: %v", err)
	}
	if res.Procedures != 2 || res.Crystals != 1 {
		t.Fatalf("expected 2 procedures and 1 crystal, got proc=%d crys=%d", res.Procedures, res.Crystals)
	}
	if res.Redaction.Total() == 0 {
		t.Fatalf("expected L1 redaction to mask secret token")
	}

	// Verify zero private path or secret leakage across every exported file.
	for _, rel := range res.FilesWritten {
		raw, err := os.ReadFile(filepath.Join(outDir, rel))
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		text := string(raw)
		if strings.Contains(text, secret) || strings.Contains(text, "/Users/alice/") {
			t.Fatalf("exported file %s leaked secret or private path:\n%s", rel, text)
		}
	}

	// Round-trip: re-ingest via internal/upstream/okf.go without loss and without
	// generated adapters/ shadowing canonical OKF sources!
	reingested, notes, err := upstream.LoadOKF(outDir, nil)
	if err != nil {
		t.Fatalf("upstream.LoadOKF round-trip failed: %v (notes=%v)", err, notes)
	}
	if len(reingested) != 2 {
		t.Fatalf("expected 2 procedural skills re-ingested from OKF bundle, got %d", len(reingested))
	}
	if len(notes) != 0 {
		t.Fatalf("expected zero duplicate/shadow notes when adapters/ exists alongside procedures/, got %v", notes)
	}

	// Verify multi-harness adapters were compiled (.claude/skills, .cursor/rules, AGENTS.md).
	if len(res.AdapterFiles) < 5 {
		t.Fatalf("expected compiled adapters across claude/cursor/agents_md, got %v", res.AdapterFiles)
	}
	if _, err := os.Stat(filepath.Join(outDir, "adapters", "AGENTS.md")); err != nil {
		t.Fatalf("expected adapters/AGENTS.md: %v", err)
	}
}

func TestDiffDistinguishesMissingCoveredAndConflict(t *testing.T) {
	peerDir := t.TempDir()
	writeFile := func(rel, content string) {
		t.Helper()
		p := filepath.Join(peerDir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	writeFile("index.md", "---\nname: peer-pack\ntype: index\n---\n# Peer Pack\n")
	// (a) Missing high-value peer procedure
	writeFile("procedures/chaos-fault-injection.md", `---
name: chaos-fault-injection
type: procedure
status: active
description: Run controlled latency and packet-loss fault injection before release.
---
Always execute staging chaos fault injection tests simulating network partitions and packet loss.
`)
	// (b) Already covered locally
	writeFile("procedures/atomic-config-writes.md", `---
name: atomic-config-writes
type: procedure
status: active
description: Stage configuration mutations via temporary file rename and manifest.
---
Always write configuration updates to a temporary file and atomically rename with rollback manifest.
`)
	// (c) Local environment conflict (peer says always use npm; local says never use npm, use bun)
	writeFile("procedures/package-manager-npm.md", `---
name: package-manager-npm
type: procedure
status: active
description: Use npm install for all JavaScript package dependencies.
---
Always use npm install and package-lock for JavaScript workspace dependencies.
`)

	localSkills := []skill.Skill{
		{
			Name:        "atomic-config-writes",
			Description: "Stage configuration mutations via temporary file rename and rollback manifest.",
			Body:        "Always write configuration updates to a temporary file and atomically rename with rollback manifest.",
		},
		{
			Name:        "bun-only-workspace",
			Description: "JavaScript workspace package manager policy.",
			Body:        "Never use npm install or package-lock in this JavaScript workspace; prefer bun.",
		},
	}

	report, err := Diff(peerDir, mem.GraphSnapshot{SpaceID: "default"}, localSkills)
	if err != nil {
		t.Fatalf("Diff: %v", err)
	}
	if len(report.MissingProcedures) != 1 || report.MissingProcedures[0].PeerSkill != "chaos-fault-injection" {
		t.Fatalf("expected 1 missing procedure (chaos-fault-injection), got %+v", report.MissingProcedures)
	}
	if len(report.AlreadyCovered) != 1 || report.AlreadyCovered[0].PeerSkill != "atomic-config-writes" {
		t.Fatalf("expected 1 already covered (atomic-config-writes), got %+v", report.AlreadyCovered)
	}
	if len(report.LocalConflicts) != 1 || report.LocalConflicts[0].PeerSkill != "package-manager-npm" {
		t.Fatalf("expected 1 local conflict (package-manager-npm), got %+v", report.LocalConflicts)
	}
}

type stubDiffStage struct {
	calls int
	reply string
}

func (s *stubDiffStage) Call(_ context.Context, _, _, _ string) (json.RawMessage, error) {
	s.calls++
	return json.RawMessage(s.reply), nil
}

func TestDiffWithStageCrossLingualAndPrivacyFailClosed(t *testing.T) {
	peerDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(peerDir, "procedures"), 0o700); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(peerDir, "index.md"), []byte("---\nname: peer\ntype: index\n---\n# Peer\n"), 0o600)
	_ = os.WriteFile(filepath.Join(peerDir, "procedures", "atomic-config-writes.md"), []byte("---\nname: atomic-config-writes\ntype: procedure\nstatus: active\ndescription: Atomic writes\n---\nAlways stage config writes via temp file and rename.\n"), 0o600)

	// Chinese local crystal expressing the same principle as the English peer skill.
	zhSnap := mem.GraphSnapshot{
		SpaceID:  "engineering",
		Crystals: []mem.Crystal{{ID: "cr-zh", Title: "原子写配置", Body: "写配置文件先落临时文件再原子重命名，避免中断损坏。"}},
	}

	// 1. Privacy fail-closed: privacy space + remote => ErrPrivacy, 0 LLM calls.
	stage := &stubDiffStage{reply: `{}`}
	_, err := DiffWithStage(context.Background(), peerDir, zhSnap, nil, stage, SemanticDiffOptions{
		PrivacySpaces: []string{"engineering"},
		Remote:        true,
	})
	if !errors.Is(err, llm.ErrPrivacy) || stage.calls != 0 {
		t.Fatalf("expected privacy fail-closed with 0 calls, got err=%v calls=%d", err, stage.calls)
	}

	// 2. Cross-lingual semantic alignment identifies Chinese crystal as already_covered.
	stage.reply = `{"items":[{"peer_skill":"atomic-config-writes","category":"already_covered","matched_local":"原子写配置","rationale":"Chinese local crystal covers atomic temp-file rename."}]}`
	rep, err := DiffWithStage(context.Background(), peerDir, zhSnap, nil, stage, SemanticDiffOptions{})
	if err != nil {
		t.Fatalf("DiffWithStage: %v", err)
	}
	if len(rep.AlreadyCovered) != 1 || rep.AlreadyCovered[0].MatchedLocal != "原子写配置" {
		t.Fatalf("expected cross-lingual already_covered match, got %+v", rep)
	}
}
