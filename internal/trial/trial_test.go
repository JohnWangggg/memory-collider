package trial

import (
	"strings"
	"testing"
)

func TestHashMatchesAuditLedgerIdentity(t *testing.T) {
	// The trial lifecycle joins against audit verdict rows by rule hash, so
	// both packages must derive identity identically: whitespace is typography.
	if Hash("  use   uv, never pip ") != Hash("use uv, never pip") {
		t.Fatal("whitespace-only differences must not change the hash")
	}
	if Hash("use uv, never pip") == Hash("use pip, never uv") {
		t.Fatal("real edits must change the hash")
	}
}

func TestParseClassificationsEnvelope(t *testing.T) {
	reply := `{"items": [{"index": 1, "kind": "rule", "risk": "additive", "reason": "格式要求"}, {"index": 2, "kind": "not_rule", "reason": "事实"}, {"index": 3, "kind": "rule", "risk": "autonomy", "reason": "自动推送"}]}`
	classes, err := ParseClassifications(reply, 3)
	if err != nil {
		t.Fatal(err)
	}
	if classes[0].Kind != KindRule || classes[0].Risk != RiskAdditive {
		t.Errorf("item 1: %+v", classes[0])
	}
	if classes[1].Kind != KindNotRule {
		t.Errorf("item 2: %+v", classes[1])
	}
	if classes[2].Risk != RiskAutonomy {
		t.Errorf("item 3: %+v", classes[2])
	}
}

func TestParseClassificationsConservativeDefault(t *testing.T) {
	// The load-bearing asymmetry: an unclear risk verdict must land in the
	// class that never auto-adopts.
	reply := `{"items": [{"index": 1, "kind": "rule", "risk": "unsure", "reason": "x"}]}`
	classes, err := ParseClassifications(reply, 1)
	if err != nil {
		t.Fatal(err)
	}
	if classes[0].Risk != RiskAutonomy {
		t.Fatalf("unclear risk must default to autonomy, got %q", classes[0].Risk)
	}
}

func TestParseClassificationsBareArrayTolerated(t *testing.T) {
	classes, err := ParseClassifications(`[{"index": 1, "kind": "rule", "risk": "additive"}]`, 1)
	if err != nil {
		t.Fatal(err)
	}
	if classes[0].Risk != RiskAdditive {
		t.Errorf("%+v", classes[0])
	}
}

func TestAddAndRemoveRoundTrip(t *testing.T) {
	body := "# Skill\n\nexisting content\n"
	withTrial, err := AddToBody(body, "verify before acting")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(withTrial, StartMarker) || !strings.Contains(withTrial, "- verify before acting") {
		t.Fatalf("trial section missing:\n%s", withTrial)
	}
	removed, err := RemoveFromBody(withTrial, "verify before acting")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(removed, "verify before acting") {
		t.Fatalf("rule not removed:\n%s", removed)
	}
	if strings.Contains(removed, StartMarker) {
		t.Fatalf("emptied trial section should collapse:\n%s", removed)
	}
}

func TestAddToBodyAppendsInsideExistingSection(t *testing.T) {
	body := "# Skill\n"
	one, _ := AddToBody(body, "rule one")
	two, err := AddToBody(one, "rule two")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(two, StartMarker) != 1 {
		t.Fatal("must not create a second trial section")
	}
	if !strings.Contains(two, "- rule one") || !strings.Contains(two, "- rule two") {
		t.Fatalf("both rules must live in the one section:\n%s", two)
	}
}

func TestLedgerRoundTrip(t *testing.T) {
	home := t.TempDir()
	if err := Append(home, Row{Action: Added, RuleText: "rule text", Skill: "s"}); err != nil {
		t.Fatal(err)
	}
	rows, err := ReadLedger(home)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].RuleHash != Hash("rule text") {
		t.Fatalf("%+v", rows)
	}
	if rows[0].TS == "" {
		t.Fatal("timestamp must be filled")
	}
}

func TestStateCollapsesToLatestRow(t *testing.T) {
	h := Hash("x")
	rows := []Row{
		{Action: Added, RuleText: "x", RuleHash: h},
		{Action: RolledBack, RuleText: "x", RuleHash: h},
	}
	state := State(rows)
	if state[h].Action != RolledBack {
		t.Fatalf("latest row must win, got %q", state[h].Action)
	}
}

func TestAddToRulesBlockNestsTrialInsideBlock(t *testing.T) {
	body := "# Rules\n\n<!-- memory-collider-rules:start -->\n- existing rule\n<!-- memory-collider-rules:end -->\n"
	out, err := AddToRulesBlock(body, "trial rule", "<!-- memory-collider-rules:start -->", "<!-- memory-collider-rules:end -->")
	if err != nil {
		t.Fatal(err)
	}
	rs := strings.Index(out, "<!-- memory-collider-rules:start -->")
	re := strings.Index(out, "<!-- memory-collider-rules:end -->")
	ts := strings.Index(out, StartMarker)
	bullet := strings.Index(out, "- trial rule")
	if !(rs < ts && ts < bullet && bullet < re) {
		t.Fatalf("trial bullet must nest inside the rules block:\n%s", out)
	}
	// audit extraction reads bullets from the block: the trial rule is inside.
}

func TestAddToRulesBlockCreatesBlockWhenMissing(t *testing.T) {
	out, err := AddToRulesBlock("# Project\n", "trial rule", "<!-- memory-collider-rules:start -->", "<!-- memory-collider-rules:end -->")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "<!-- memory-collider-rules:start -->") || !strings.Contains(out, "- trial rule") {
		t.Fatalf("block not created:\n%s", out)
	}
}

func TestAddToRulesBlockAppendsInsideExistingTrialSection(t *testing.T) {
	one, _ := AddToRulesBlock("# P\n", "rule one", "<!-- memory-collider-rules:start -->", "<!-- memory-collider-rules:end -->")
	two, err := AddToRulesBlock(one, "rule two", "<!-- memory-collider-rules:start -->", "<!-- memory-collider-rules:end -->")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(two, StartMarker) != 1 || !strings.Contains(two, "- rule one") || !strings.Contains(two, "- rule two") {
		t.Fatalf("both rules must share one trial section:\n%s", two)
	}
	// Removal still works with the nested markers.
	removed, err := RemoveFromBody(two, "rule one")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(removed, "rule one") || !strings.Contains(removed, "rule two") {
		t.Fatalf("nested removal broken:\n%s", removed)
	}
}
