package appui

import (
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
