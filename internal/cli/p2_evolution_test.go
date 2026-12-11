package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/johnwangggg/memory-collider/internal/patch"
	"github.com/johnwangggg/memory-collider/internal/retro"
)

func TestP2ThreeWayEvolutionApplyAndRollback(t *testing.T) {
	srv := mockSynthesizeLLMServer(t, `{"structural_gaps":[]}`)
	defer srv.Close()

	home, targetPath, graphPath := setupSynthesizeHome(t, srv.URL, true, nil)

	baseSkill := "---\nname: release-discipline\ndescription: Release checklist.\n---\n\n# Release Discipline\n\n## Checks\n\n- Run unit tests before tagging.\n"
	upstreamV2 := "---\nname: release-discipline\ndescription: Release checklist.\n---\n\n# Release Discipline\n\n## Checks\n\n- Run unit tests before tagging.\n- Verify deterministic cross-compile builds across target platforms before tagging.\n"
	localWithPreserve := "---\nname: release-discipline\ndescription: Release checklist.\n---\n\n# Release Discipline\n\n## Checks\n\n- Run unit tests before tagging.\n\n<!-- memory-collider:preserve:start -->\n- Internal release signing key stays offline on hardware token.\n<!-- memory-collider:preserve:end -->\n"

	write := func(rel, body string) string {
		p := filepath.Join(home, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	write("cache/bases/eng-pack/release-discipline/SKILL.md", baseSkill)
	write("cache/fetched/eng-pack/release-discipline/SKILL.md", upstreamV2)
	localPath := write("canonical/global/release-discipline/SKILL.md", localWithPreserve)

	applyReportPath := filepath.Join(home, "upgrades.json")
	stdout, _, err := runCLIForTest("--home", home, "retro",
		"--full",
		"--graph", graphPath,
		"--emit-report", applyReportPath,
		"--json",
	)
	if err != nil {
		t.Fatalf("collider retro --emit-report failed: %v", err)
	}
	var retroRep retro.Report
	if err := json.Unmarshal([]byte(stdout), &retroRep); err != nil {
		t.Fatalf("invalid retro JSON: %v\n%s", err, stdout)
	}
	if len(retroRep.UpgradeProposals) != 1 || retroRep.UpgradeProposals[0].CollisionType != "upstream_upgrade" {
		t.Fatalf("expected 1 upstream_upgrade proposal, got %+v", retroRep.UpgradeProposals)
	}

	// Apply via existing human-gated transactional `collider apply`!
	applyOut, _, err := runCLIForTest("--home", home, "apply", applyReportPath, "--yes", "--json")
	if err != nil {
		t.Fatalf("collider apply upgrades.json failed: %v", err)
	}
	var applyDoc struct {
		Stamp string `json:"stamp"`
	}
	if err := json.Unmarshal([]byte(applyOut), &applyDoc); err != nil {
		t.Fatalf("invalid apply JSON: %v\n%s", err, applyOut)
	}

	afterLocal, err := os.ReadFile(localPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(afterLocal), "Verify deterministic cross-compile builds across target platforms before tagging.") {
		t.Fatalf("applied local skill missing upstream upgrade:\n%s", string(afterLocal))
	}
	if gotPreserved := patch.PreservedBlocks(string(afterLocal)); len(gotPreserved) != 1 || !strings.Contains(gotPreserved[0], "hardware token") {
		t.Fatalf("preserve zone damaged after apply: %v", gotPreserved)
	}
	afterTarget, err := os.ReadFile(targetPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(afterTarget), "release-discipline") {
		t.Fatalf("expected compiled upgrade in %s", targetPath)
	}

	// Rollback cleanly restores both canonical skill and compiled target.
	histEntries, err := os.ReadDir(filepath.Join(home, "history"))
	if err != nil || len(histEntries) == 0 {
		t.Fatalf("expected rollback stamp in history/, err=%v", err)
	}
	stamp := histEntries[len(histEntries)-1].Name()
	if _, _, err := runCLIForTest("--home", home, "rollback", stamp); err != nil {
		t.Fatalf("collider rollback %s failed: %v", stamp, err)
	}
	restoredLocal, _ := os.ReadFile(localPath)
	if string(restoredLocal) != localWithPreserve {
		t.Fatalf("rollback did not restore canonical skill cleanly:\n%s", string(restoredLocal))
	}
	restoredTarget, _ := os.ReadFile(targetPath)
	if string(restoredTarget) != "# Existing Rules\n" {
		t.Fatalf("rollback did not restore AGENTS.md:\n%s", string(restoredTarget))
	}
}

func TestP1EndToEndAdoptCommunityPackAndThreeWayEvolution(t *testing.T) {
	srv := mockSynthesizeLLMServer(t, `{"triage":[{"benchmark_name":"golang-concurrency","bucket":"high_value_gap_pilot","rationale":"Active Go daemon concurrency work needs leak prevention.","benchmark_anchor":"Tie every goroutine lifetime to a context."}],"structural_gaps":[]}`)
	defer srv.Close()

	home, targetPath, graphPath := setupSynthesizeHome(t, srv.URL, true, nil)

	communityV1 := "---\n" +
		"name: golang-concurrency\n" +
		"description: \"Golang concurrency design and goroutine lifecycle checks.\"\n" +
		"metadata:\n" +
		"  author: samber\n" +
		"  version: \"1.2.1\"\n" +
		"  openclaw:\n" +
		"    emoji: \"⚡\"\n" +
		"    requires:\n" +
		"      bins:\n" +
		"        - go\n" +
		"---\n\n" +
		"# Go Concurrency\n\n" +
		"## Checks\n\n" +
		"- Tie every goroutine lifetime to a cancellable context.\n"

	communityV2 := communityV1 + "- Bound worker pool queues to prevent unbounded memory growth under backpressure.\n"

	write := func(rel, body string) string {
		p := filepath.Join(home, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	basePath := write("cache/bases/golang-skills/golang-concurrency/SKILL.md", communityV1)

	// 1. Default adopt via <upstream>/<skill> shorthand refuses non-string metadata with actionable hint.
	_, _, err := runCLIForTest("--home", home, "adopt", "golang-skills/golang-concurrency")
	if err == nil || !strings.Contains(err.Error(), "--normalize-metadata") {
		t.Fatalf("expected default adopt on nested metadata to hint --normalize-metadata, got %v", err)
	}

	// 2. Explicit --normalize-metadata adopts via shorthand cleanly without mutating cache/bases/.
	adoptOut, _, err := runCLIForTest("--home", home, "adopt", "golang-skills/golang-concurrency", "--normalize-metadata", "--json")
	if err != nil {
		t.Fatalf("adopt --normalize-metadata failed: %v", err)
	}
	if !strings.Contains(adoptOut, `"metadata_normalized": true`) {
		t.Fatalf("expected metadata_normalized in adopt JSON, got:\n%s", adoptOut)
	}
	if baseAfter, _ := os.ReadFile(basePath); string(baseAfter) != communityV1 {
		t.Fatal("adopt must never mutate cache/bases/")
	}

	// 3. Add a local Chinese override section, then simulate upstream publishing v2 into cache/fetched/.
	localPath := filepath.Join(home, "canonical", "global", "golang-concurrency", "SKILL.md")
	localBeforeBytes, err := os.ReadFile(localPath)
	if err != nil {
		t.Fatalf("read adopted canonical skill: %v", err)
	}
	localWithOverride := string(localBeforeBytes) + "\n## 本地覆盖\n\n- Keep daemon spawn/adopt heartbeat checks intact.\n"
	if err := os.WriteFile(localPath, []byte(localWithOverride), 0o600); err != nil {
		t.Fatal(err)
	}
	write("cache/fetched/golang-skills/golang-concurrency/SKILL.md", communityV2)

	// 4. First-class `retro --upstream golang-skills --emit-report` emits the three-way upgrade proposal.
	applyReportPath := filepath.Join(home, "golang-upgrades.json")
	retroOut, _, err := runCLIForTest("--home", home, "retro",
		"--upstream", "golang-skills",
		"--graph", graphPath,
		"--emit-report", applyReportPath,
		"--json",
	)
	if err != nil {
		t.Fatalf("retro --upstream --emit-report failed: %v", err)
	}
	var retroRep retro.Report
	if err := json.Unmarshal([]byte(retroOut), &retroRep); err != nil {
		t.Fatalf("unmarshal retro JSON: %v", err)
	}
	if len(retroRep.UpgradeProposals) != 1 || retroRep.UpgradeProposals[0].SkillName != "golang-concurrency" {
		t.Fatalf("expected 1 upstream_upgrade for golang-concurrency, got %+v", retroRep.UpgradeProposals)
	}

	// 5. Transactional apply lands the new upstream rule while preserving ## 本地覆盖 verbatim.
	applyOut, _, err := runCLIForTest("--home", home, "apply", applyReportPath, "--yes", "--json")
	if err != nil {
		t.Fatalf("apply golang-upgrades.json failed: %v", err)
	}
	if !strings.Contains(applyOut, `"action": "written"`) {
		t.Fatalf("expected written outcome in apply JSON:\n%s", applyOut)
	}
	afterLocal, _ := os.ReadFile(localPath)
	if !strings.Contains(string(afterLocal), "Bound worker pool queues") || !strings.Contains(string(afterLocal), "Keep daemon spawn/adopt heartbeat checks intact.") {
		t.Fatalf("three-way apply lost either upstream upgrade or local override:\n%s", string(afterLocal))
	}

	// 6. Single-stamp rollback restores both canonical skill and target file cleanly.
	histEntries, err := os.ReadDir(filepath.Join(home, "history"))
	if err != nil || len(histEntries) == 0 {
		t.Fatalf("expected rollback stamp in history/, err=%v", err)
	}
	stamp := histEntries[len(histEntries)-1].Name()
	if _, _, err := runCLIForTest("--home", home, "rollback", stamp); err != nil {
		t.Fatalf("rollback %s failed: %v", stamp, err)
	}
	restoredLocal, _ := os.ReadFile(localPath)
	if string(restoredLocal) != localWithOverride {
		t.Fatalf("rollback did not restore canonical skill cleanly:\n%s", string(restoredLocal))
	}
	if _, err := os.ReadFile(targetPath); err != nil {
		t.Fatalf("targetPath missing after rollback: %v", err)
	}
}

func TestAdoptCachedUpstreamShorthandAndAmbiguityGate(t *testing.T) {
	home := setupHome(t)
	body := "---\nname: shared-skill\ndescription: Shared test skill.\n---\n\n## Rules\n\n- Check inputs.\n"
	for _, up := range []string{"pack-a", "pack-b"} {
		dir := filepath.Join(home, "cache", "bases", up, "shared-skill")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	uniqueDir := filepath.Join(home, "cache", "bases", "pack-a", "unique-leaf")
	if err := os.MkdirAll(uniqueDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(uniqueDir, "SKILL.md"), []byte("---\nname: unique-leaf\ndescription: Unique leaf skill.\n---\n\n## Rules\n\n- Keep it simple.\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Unique single-name shorthand resolves cleanly.
	if _, _, err := runCLIForTest("--home", home, "adopt", "unique-leaf", "--dry-run"); err != nil {
		t.Fatalf("expected unique cached skill shorthand to resolve, got %v", err)
	}

	// Ambiguous single-name shorthand fails closed and names every matching upstream.
	_, _, err := runCLIForTest("--home", home, "adopt", "shared-skill", "--dry-run")
	if err == nil || !strings.Contains(err.Error(), "pack-a/shared-skill") || !strings.Contains(err.Error(), "pack-b/shared-skill") {
		t.Fatalf("expected ambiguous shorthand to fail closed naming both upstreams, got %v", err)
	}

	// Qualified <upstream>/<skill> resolves unambiguously.
	if _, _, err := runCLIForTest("--home", home, "adopt", "pack-b/shared-skill", "--dry-run"); err != nil {
		t.Fatalf("expected qualified upstream/skill shorthand to resolve, got %v", err)
	}
}
