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
