package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeCompileReport drops a report whose accepted collision patches the canonical
// file, hashed so `collider apply` accepts it.
func writeCompileReport(t *testing.T, home, canonPath, patched string) string {
	t.Helper()
	raw, err := os.ReadFile(canonPath)
	if err != nil {
		t.Fatalf("read canonical: %v", err)
	}
	report := map[string]any{
		"version": "1", "generated_at": "2026-11-26T05:00:00Z", "model": "manual",
		"collisions": []map[string]any{{
			"skill_name": "my-debug", "collision_type": "missing_guardrail",
			"confidence":    0.9,
			"evidence_refs": []map[string]any{{"thread_id": "omp-1", "verbatim_quote": "别猜了，先看日志"}},
			"rationale":     "证据优先。", "patch_ops": []map[string]any{},
			"path": canonPath, "base_hash": hashText(string(raw)),
			"patched": patched, "diff": "", "tokens_after": 90,
			"nowledge_mem_actions": map[string]any{
				"propose_improvement": "Add a no-guessing rule.",
				"suggest_check":       map[string]any{"task": "agent guesses", "must_include": "先看日志"},
			},
		}},
		"rejected": []any{}, "clusters": []any{},
	}
	path := filepath.Join(home, "reports", "apply.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	rawReport, err := json.Marshal(report)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if err := os.WriteFile(path, rawReport, 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	return path
}

func TestApplyCompilesToTargetsAndRollbackUndoesThem(t *testing.T) {
	home := compiledHome(t)
	source := writeAdoptSource(t, home, adoptSkill)
	if _, _, err := runCLI(t, "adopt", source); err != nil {
		t.Fatalf("adopt: %v", err)
	}
	canon := filepath.Join(home, "canonical", "global", "my-debug", "SKILL.md")
	patched := strings.Replace(adoptSkill, "- Read the failing output verbatim before proposing a fix.",
		"- Read the failing output verbatim before proposing a fix.\n- Never guess a stack trace.", 1)
	report := writeCompileReport(t, home, canon, patched)

	out, errOut, err := runCLI(t, "apply", report)
	if err != nil {
		t.Fatalf("apply: %v (stderr %s)", err, errOut)
	}
	if !strings.Contains(out, "written") || !strings.Contains(out, "agents_md") {
		t.Fatalf("apply must report the canonical write and the compiled targets:\n%s", out)
	}
	if raw, err := os.ReadFile(canon); err != nil || !strings.Contains(string(raw), "Never guess a stack trace.") {
		t.Fatalf("canonical not patched: %v", err)
	}
	for _, path := range []string{
		filepath.Join(home, "out", "claude", "skills", "my-debug", "SKILL.md"),
		filepath.Join(home, "out", "AGENTS.md"),
		filepath.Join(home, "out", "cursor", "rules", "my-debug.mdc"),
	} {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("target not refreshed %s: %v", path, err)
		}
		if !strings.Contains(string(raw), "Never guess a stack trace.") {
			t.Fatalf("target %s still has the old rule", path)
		}
	}

	stamps := listBackupStamps(home)
	applyStamp := stamps[len(stamps)-1]
	if _, _, err := runCLI(t, "rollback", applyStamp); err != nil {
		t.Fatalf("rollback apply stamp: %v", err)
	}
	if raw, err := os.ReadFile(filepath.Join(home, "out", "AGENTS.md")); err != nil || strings.Contains(string(raw), "Never guess a stack trace.") {
		t.Fatalf("rollback must undo the compiled target: %v", err)
	}
}

func TestApplyRefusesADriftedCanonical(t *testing.T) {
	home := compiledHome(t)
	source := writeAdoptSource(t, home, adoptSkill)
	if _, _, err := runCLI(t, "adopt", source); err != nil {
		t.Fatalf("adopt: %v", err)
	}
	canon := filepath.Join(home, "canonical", "global", "my-debug", "SKILL.md")
	report := writeCompileReport(t, home, canon, adoptSkill+"- hand edit.\n")
	if err := os.WriteFile(canon, []byte(adoptSkill+"- edited after the report.\n"), 0o600); err != nil {
		t.Fatalf("edit canonical: %v", err)
	}
	out, _, err := runCLI(t, "apply", report)
	if err == nil {
		t.Fatalf("a drifted canonical must be refused, got %q", out)
	}
	if !strings.Contains(out, "refused") {
		t.Fatalf("the refusal must be reported:\n%s", out)
	}
}
