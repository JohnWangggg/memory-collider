package skill

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func seed(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
}

const base = `---
name: api-security-review
description: Review APIs for auth and injection flaws
tags: [security, api]
---

# API Security Review

## Core Rules

- Verify authz on every route.
`

func TestLoadBasesKeepsFrontmatterForPatching(t *testing.T) {
	home := t.TempDir()
	seed(t, filepath.Join(home, "cache", "bases", "fixture", "api-security-review", "SKILL.md"), base)

	loaded, err := LoadBases(home)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(loaded) != 1 {
		t.Fatalf("expected one skill, got %d", len(loaded))
	}
	entry := loaded[0]
	if entry.Name != "api-security-review" || entry.Upstream != "fixture" {
		t.Fatalf("unexpected entry: %+v", entry)
	}
	if !strings.HasPrefix(entry.Base, "---\n") {
		t.Fatalf("base lost its frontmatter, so update_frontmatter cannot work:\n%s", entry.Base)
	}
	if entry.Description == "" || len(entry.Tags) != 2 {
		t.Fatalf("metadata not parsed: %+v", entry)
	}
	if entry.HasLocal {
		t.Fatal("no canonical copy exists yet")
	}
	if entry.Target() != entry.Base {
		t.Fatal("target must fall back to base when nothing is local")
	}
}

func TestAttachLocalPairsCanonicalCopyWithItsBase(t *testing.T) {
	home := t.TempDir()
	seed(t, filepath.Join(home, "cache", "bases", "fixture", "api-security-review", "SKILL.md"), base)
	seed(t, filepath.Join(home, "canonical", "global", "api-security-review", "SKILL.md"),
		base+"\n- Local: internal gateway requires mTLS.\n")
	seed(t, filepath.Join(home, "canonical", "global", "handwritten", "SKILL.md"),
		"---\nname: handwritten\ndescription: not from upstream\n---\n\n# Handwritten\n")

	bases, err := LoadBases(home)
	if err != nil {
		t.Fatalf("bases: %v", err)
	}
	merged, err := AttachLocal(home, bases)
	if err != nil {
		t.Fatalf("attach: %v", err)
	}
	if len(merged) != 2 {
		t.Fatalf("expected base+local pair plus the handwritten skill, got %d", len(merged))
	}
	byName := map[string]Skill{}
	for _, entry := range merged {
		byName[entry.Name] = entry
	}
	paired := byName["api-security-review"]
	if !paired.HasLocal || !strings.Contains(paired.Local, "mTLS") || !strings.Contains(paired.Base, "Verify authz") {
		t.Fatalf("pairing lost one side: %+v", paired)
	}
	if paired.Target() != paired.Local {
		t.Fatal("a patch must land on the local copy once it exists")
	}
	hand := byName["handwritten"]
	if hand.HasLocal != true || hand.Base != "" || hand.Upstream != "" {
		t.Fatalf("handwritten skill must stay local-only: %+v", hand)
	}
	if len(loadMust(t, home)) != 2 {
		t.Fatal("merge must not duplicate entries")
	}
}

func loadMust(t *testing.T, home string) []Skill {
	t.Helper()
	bases, err := LoadBases(home)
	if err != nil {
		t.Fatalf("bases: %v", err)
	}
	merged, err := AttachLocal(home, bases)
	if err != nil {
		t.Fatalf("attach: %v", err)
	}
	return merged
}

func TestParseRejectsUnclosedFrontmatter(t *testing.T) {
	if _, _, err := Parse("---\nname: x\n# no closing fence"); err == nil {
		t.Fatal("unclosed frontmatter must be an error, not silently treated as body")
	}
	if meta, body, err := Parse("# plain markdown\n"); err != nil || meta.Name != "" || !strings.HasPrefix(body, "# plain") {
		t.Fatalf("plain markdown must pass through: %+v %q %v", meta, body, err)
	}
}

func TestRecallRewardsTagAndTextOverlap(t *testing.T) {
	catalog := []Skill{
		{Name: "api-security-review", Description: "auth and injection review", Tags: []string{"security"}},
		{Name: "react-performance-audit", Description: "memoization and waterfalls", Tags: []string{"react"}},
	}
	ranked := Recall("SQL injection in the auth handler", nil, catalog, 3)
	if len(ranked) != 1 || ranked[0].Name != "api-security-review" {
		t.Fatalf("recall picked the wrong skill: %+v", ranked)
	}
	if ranked := Recall("跳过了构建验证", []string{"react"}, catalog, 3); len(ranked) != 1 || ranked[0].Name != "react-performance-audit" {
		t.Fatalf("tag hit must rank the skill: %+v", ranked)
	}
}

// Stage 2's prompt is written against four inputs and has to be able to tell the
// upstream's newest text apart from the baseline it was merged into. Both come off
// disk, from two directories that must not be confused with each other.
func TestLoadBasesCarriesBothSnapshots(t *testing.T) {
	home := t.TempDir()
	seed(t, filepath.Join(home, "cache", "bases", "fixture", "api-security-review", "SKILL.md"), base)
	fetched := base + "\n- Upstream: rotate keys every 30 days.\n"
	seed(t, filepath.Join(home, "cache", "fetched", "fixture", "api-security-review", "SKILL.md"), fetched)

	loaded, err := LoadBases(home)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(loaded) != 1 {
		t.Fatalf("expected one skill, got %d", len(loaded))
	}
	entry := loaded[0]
	if entry.Base != base {
		t.Fatalf("base must stay the baseline:\n%s", entry.Base)
	}
	if entry.UpstreamBody != fetched {
		t.Fatalf("upstream body must be the fetched copy:\n%s", entry.UpstreamBody)
	}
	if !strings.Contains(entry.UpstreamPath, filepath.Join("cache", "fetched", "fixture")) {
		t.Fatalf("upstream path points at %s", entry.UpstreamPath)
	}
}

// The specification types metadata as "a map from string keys to string values".
// yaml's own complaint ("cannot unmarshal !!int into string") never names the
// field, so an author reading it cannot tell what to fix.
func TestParseNamesTheMetadataKeyWithANonStringValue(t *testing.T) {
	_, _, err := Parse("---\nname: demo\ndescription: d\nmetadata:\n  owner: john\n  tier: 3\n---\nbody\n")
	if err == nil {
		t.Fatal("a non-string metadata value must be refused")
	}
	if !strings.Contains(err.Error(), "metadata.tier") || !strings.Contains(err.Error(), "string") {
		t.Fatalf("the refusal must name the key and the rule: %v", err)
	}

	meta, _, err := Parse("---\nname: demo\ndescription: d\nmetadata:\n  owner: john\n---\nbody\n")
	if err != nil {
		t.Fatalf("string metadata must parse: %v", err)
	}
	if meta.Metadata["owner"] != "john" {
		t.Fatalf("metadata was not read: %+v", meta.Metadata)
	}
}

func TestParseExternalAndLoadBasesAllowNestedMetadataMaps(t *testing.T) {
	raw := "---\n" +
		"name: golang-uber-fx\n" +
		"description: \"DI wiring with uber-go/fx\"\n" +
		"metadata:\n" +
		"  author: samber\n" +
		"  version: \"1.2.2\"\n" +
		"  openclaw:\n" +
		"    emoji: \"x\"\n" +
		"    requires:\n" +
		"      bins:\n" +
		"        - go\n" +
		"---\n" +
		"# Using uber-go/fx\n"

	// Strict Parse still refuses non-string metadata for canonical skills.
	if _, _, err := Parse(raw); err == nil {
		t.Fatal("strict Parse must still refuse nested metadata maps")
	}

	// ParseExternal accepts nested metadata while retaining string entries.
	meta, body, err := ParseExternal(raw)
	if err != nil {
		t.Fatalf("ParseExternal failed on nested metadata map: %v", err)
	}
	if meta.Name != "golang-uber-fx" || meta.Metadata["author"] != "samber" || !strings.Contains(body, "uber-go/fx") {
		t.Fatalf("unexpected ParseExternal result: meta=%+v body=%q", meta, body)
	}

	// LoadBases loads cached upstream benchmark skills with nested metadata.
	home := t.TempDir()
	skillDir := filepath.Join(home, "cache", "bases", "golang-skills", "golang-uber-fx")
	if err := os.MkdirAll(skillDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	bases, err := LoadBases(home)
	if err != nil {
		t.Fatalf("LoadBases: %v", err)
	}
	if len(bases) != 1 || bases[0].Upstream != "golang-skills" || bases[0].Name != "golang-uber-fx" {
		t.Fatalf("expected 1 loaded upstream base skill, got %+v", bases)
	}
}

func TestNormalizeMetadataForCanonicalFlattensNestedCommunityMetadata(t *testing.T) {
	raw := "---\n" +
		"name: golang-concurrency\n" +
		"description: \"Golang concurrency design\"\n" +
		"license: MIT\n" +
		"metadata:\n" +
		"  author: samber\n" +
		"  version: \"1.2.1\"\n" +
		"  openclaw:\n" +
		"    emoji: \"⚡\"\n" +
		"    requires:\n" +
		"      bins:\n" +
		"        - go\n" +
		"    install: []\n" +
		"allowed-tools: Read Edit Bash(go:*)\n" +
		"---\n\n" +
		"# Go Concurrency\n\n" +
		"- Always tie goroutine lifetimes to a cancellable context.\n"

	normalized, changed, err := NormalizeMetadataForCanonical(raw)
	if err != nil {
		t.Fatalf("NormalizeMetadataForCanonical: %v", err)
	}
	if !changed {
		t.Fatal("expected changed=true for nested metadata")
	}
	meta, body, err := Parse(normalized)
	if err != nil {
		t.Fatalf("strict Parse failed after normalization: %v\n%s", err, normalized)
	}
	if meta.Name != "golang-concurrency" || meta.Metadata["author"] != "samber" || meta.Metadata["openclaw.requires.bins"] != "go" {
		t.Fatalf("unexpected normalized metadata: %+v", meta.Metadata)
	}
	if !strings.Contains(normalized, "allowed-tools: Read Edit Bash(go:*)") {
		t.Fatalf("expected non-metadata frontmatter keys preserved:\n%s", normalized)
	}
	if !strings.Contains(body, "Always tie goroutine lifetimes to a cancellable context.") {
		t.Fatalf("expected body preserved verbatim:\n%s", body)
	}
	// Already-compliant inputs return untouched with changed=false.
	again, changedAgain, err := NormalizeMetadataForCanonical(normalized)
	if err != nil || changedAgain || again != normalized {
		t.Fatalf("expected idempotent no-op on spec-compliant skill: changed=%v err=%v", changedAgain, err)
	}
}
