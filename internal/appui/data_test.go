package appui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRuleTextKeepsFullCopy(t *testing.T) {
	long := "标题: # 标题\n\n第一段规则。\n\n" + strings.Repeat("细节。", 200)
	full := fullRuleText(long)
	if !strings.Contains(full, "第一段规则。") || !strings.HasSuffix(full, "细节。") {
		t.Fatalf("full text lost the body or its ending: %q", full)
	}
	if strings.Contains(full, "标题: # 标题") {
		t.Fatalf("full text kept the harvesting title: %q", full)
	}
	if len(full) <= 400 {
		t.Fatalf("test input did not exercise the long-rule path: %d", len(full))
	}
	if summary := shortRuleText(long); len(summary) <= 400 || !strings.HasSuffix(summary, "…") {
		t.Fatalf("summary should be the truncated row form, got length %d", len(summary))
	}
}

func TestVerdictProject(t *testing.T) {
	if got := verdictProject("project:/tmp/demo-project"); got != "demo-project" {
		t.Fatalf("project basename: %q", got)
	}
	if got := verdictProject("plain-skill"); got != "skills" {
		t.Fatalf("skill bucket: %q", got)
	}
}

func TestLoadSnapshotUsesExplicitHome(t *testing.T) {
	home := t.TempDir()
	state := filepath.Join(home, "state")
	if err := os.MkdirAll(state, 0o700); err != nil {
		t.Fatal(err)
	}
	row := `{"ts":"2026-01-01T00:00:00Z","action":"added","rule_hash":"hash-1","rule_text":"标题: # 标题\n\n必须先看日志。","skill":"demo","source":"test"}` + "\n"
	if err := os.WriteFile(filepath.Join(state, "trials.jsonl"), []byte(row), 0o600); err != nil {
		t.Fatal(err)
	}
	snap := LoadSnapshot(home)
	if snap.Home != state || len(snap.Rules) != 1 || snap.Rules[0].Hash != "hash-1" {
		t.Fatalf("explicit home was not honored: %+v", snap)
	}
	empty := LoadSnapshot(t.TempDir())
	if len(empty.Rules) != 0 {
		t.Fatalf("an empty explicit home must not fall back to the user's real ledger: %+v", empty)
	}
}

func TestUIPrefsUseExplicitHome(t *testing.T) {
	home := t.TempDir()
	if err := saveUIPrefs(home, uiPreferences{Skin: skinPaperOrangeName}); err != nil {
		t.Fatalf("save prefs: %v", err)
	}
	if got := loadUIPrefs(home); got.Skin != skinPaperOrangeName {
		t.Fatalf("explicit home prefs not loaded: %+v", got)
	}
	if got := loadUIPrefs(t.TempDir()); got.Skin != skinObsidianName {
		t.Fatalf("empty explicit home must not inherit the user's real prefs: %+v", got)
	}
}
