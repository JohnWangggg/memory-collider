package collide

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/johnwangggg/memory-collider/internal/skill"
	"github.com/johnwangggg/memory-collider/internal/trace"
)

// The briefing is context the model may read but may never cite. These tests pin two
// things the code cannot express in a type: which bucket a briefing travels with, and
// that a bucket with no briefing of its own borrows nothing from a neighbour.

func TestStage1CarriesTheBriefingOnlyToItsOwnSpace(t *testing.T) {
	var payloads []map[string]any
	stage1 := StageFunc(func(_ context.Context, _ string, user string, space string) (json.RawMessage, error) {
		var payload map[string]any
		if err := json.Unmarshal([]byte(user), &payload); err != nil {
			t.Errorf("stage 1 payload is not JSON: %v", err)
		}
		payload["_space"] = space
		payloads = append(payloads, payload)
		return json.RawMessage(`{"clusters":[]}`), nil
	})
	runner := Runner{Stage1: stage1, Stage2: noStage(t), Redactor: testEngine(t), Options: Options{
		Briefing: Briefing{
			SpaceID:      "work",
			Instructions: "Always answer in Chinese.",
			Memories:     42,
			Skills:       []BriefingSkill{{ID: "skill_1", Name: "debug", Description: "read the log first"}},
		},
	}}
	threads := []trace.Thread{
		{ID: "t-work", SpaceID: "work", Messages: frictionMessages()},
		{ID: "t-home", SpaceID: "home", Messages: frictionMessages()},
	}
	if _, err := runner.Run(context.Background(), threads, nil, "work", "test-model"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(payloads) != 2 {
		t.Fatalf("expected one call per space, got %d", len(payloads))
	}
	for _, payload := range payloads {
		space, _ := payload["_space"].(string)
		context, present := payload["context"]
		if space == "work" {
			if !present {
				t.Fatal("the work bucket lost its briefing")
			}
			view := context.(map[string]any)
			if view["instructions"] != "Always answer in Chinese." {
				t.Fatalf("instructions lost: %+v", view)
			}
			if skills, _ := view["mem_skills"].([]any); len(skills) != 1 {
				t.Fatalf("compiled skills lost: %+v", view["mem_skills"])
			}
			continue
		}
		// 设计规格 FR-3 L3: another space's instructions must never ride along, even
		// though the briefing describes an equally valid space.
		if present {
			t.Fatalf("the home bucket borrowed the work briefing: %+v", context)
		}
	}
}

func TestAnEmptyBriefingAddsNoContextKey(t *testing.T) {
	var seen map[string]any
	stage1 := StageFunc(func(_ context.Context, _ string, user string, _ string) (json.RawMessage, error) {
		_ = json.Unmarshal([]byte(user), &seen)
		return json.RawMessage(`{"clusters":[]}`), nil
	})
	runner := Runner{Stage1: stage1, Stage2: noStage(t), Redactor: testEngine(t), Options: Options{}}
	threads := []trace.Thread{{ID: "t1", SpaceID: "work", Messages: frictionMessages()}}
	if _, err := runner.Run(context.Background(), threads, nil, "work", "test-model"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if _, present := seen["context"]; present {
		t.Fatalf("an empty briefing must not add a key the prompt then has to explain: %+v", seen)
	}
}

func TestStage2TellsTheModelWhichSkillsMemAlreadyHas(t *testing.T) {
	var stage2 map[string]any
	runner := Runner{
		Stage1: StageFunc(func(context.Context, string, string, string) (json.RawMessage, error) {
			return json.RawMessage(clusterReply()), nil
		}),
		Stage2: StageFunc(func(_ context.Context, _ string, user string, _ string) (json.RawMessage, error) {
			if err := json.Unmarshal([]byte(user), &stage2); err != nil {
				t.Errorf("stage 2 payload is not JSON: %v", err)
			}
			return json.RawMessage(`{"collisions":[]}`), nil
		}),
		Redactor: testEngine(t),
		Options: Options{
			MinConfidence:  0.75,
			MaxSuggestions: 8,
			TopK:           3,
			ReplayMessages: 40,
			Briefing: Briefing{
				SpaceID: "work",
				Skills:  []BriefingSkill{{ID: "skill_9", Name: "read-before-edit", Description: "grep before edit"}},
			},
		},
	}
	catalog := []skill.Skill{{Name: "systematic-debugging", Description: "debug by evidence", Tags: []string{"debug"}, Base: "---\nname: systematic-debugging\n---\n\n## Core Rules\n- read the log\n"}}
	threads := []trace.Thread{{ID: "t1", SpaceID: "work", Messages: frictionMessages()}}
	if _, err := runner.Run(context.Background(), threads, catalog, "work", "test-model"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	raw, present := stage2["mem_skills"]
	if !present {
		t.Fatalf("stage 2 lost the compiled skills: %+v", stage2)
	}
	entries, _ := raw.([]any)
	if len(entries) != 1 {
		t.Fatalf("expected one compiled skill, got %+v", raw)
	}
	entry := entries[0].(map[string]any)
	if entry["name"] != "read-before-edit" || entry["skill_id"] != "skill_9" {
		t.Fatalf("compiled skill lost its identity: %+v", entry)
	}
	// The candidates must stay separate: a compiled skill is not in the catalog, so
	// the gatekeeper cannot accept a patch against it.
	skills, _ := stage2["skills"].([]any)
	for _, candidate := range skills {
		if name, _ := candidate.(map[string]any)["skill_name"].(string); name == "read-before-edit" {
			t.Fatal("a compiled Mem skill must not become a patchable candidate")
		}
	}
}

func TestBriefingViewIsStableShape(t *testing.T) {
	view := Briefing{}.view()
	for _, key := range []string{"space_id", "instructions", "working_memory", "memory_count", "mem_skills", "crystals"} {
		if _, present := view[key]; !present {
			t.Fatalf("the view lost %q; the prompt's rule reads it", key)
		}
	}
	empty := Briefing{}
	if !empty.Empty() {
		t.Fatal("a zero briefing must be empty")
	}
	withMemory := Briefing{WorkingMemory: "x"}
	if withMemory.Empty() {
		t.Fatal("a briefing with a working memory must not be empty")
	}
	if got := strings.TrimSpace(empty.Instructions); got != "" {
		t.Fatalf("a zero briefing carries no instructions, got %q", got)
	}
}

func TestStage2SurfacesCrystalsAndCommunitiesWithRedactionAndSpaceIsolation(t *testing.T) {
	bySpace := map[string]map[string]any{}
	runner := Runner{
		Stage1: StageFunc(func(_ context.Context, _ string, _ string, space string) (json.RawMessage, error) {
			return json.RawMessage(`{"clusters":[{"cluster_id":"fc_001","space_id":"` + space + `","friction_category":"tool_error_loop","tech_stack":["go"],
				"occurrences":1,"severity":"high","summary":"debugging loop",
				"evidences":[{"source_adapter":"opencode","thread_id":"t-` + space + `","message_range":[2,4],
				"timestamp":"2026-11-26T01:00:00Z","tool_error_count":2,"verbatim_quote":"fatal error: all goroutines are asleep - deadlock!"}]}]}`), nil
		}),
		Stage2: StageFunc(func(_ context.Context, _ string, user string, space string) (json.RawMessage, error) {
			var payload map[string]any
			if err := json.Unmarshal([]byte(user), &payload); err != nil {
				t.Errorf("stage 2 payload is not JSON: %v", err)
			}
			bySpace[space] = payload
			return json.RawMessage(`{"collisions":[]}`), nil
		}),
		Redactor: testEngine(t),
		Options: Options{
			MinConfidence:  0.75,
			MaxSuggestions: 8,
			TopK:           3,
			ReplayMessages: 40,
			Briefing: Briefing{
				SpaceID: "work",
				CrystalDetails: []BriefingCrystal{{
					ID:         "cr-1",
					Title:      "Keep writes reversible",
					Body:       "Never leak sk-proj-1234567890abcdefghijklmnop when staging files.",
					UnitType:   "procedure",
					Importance: 0.9,
					SourceIDs:  []string{"mem-1", "mem-2"},
				}},
				Communities: []BriefingCommunity{{
					ID:          "comm-1",
					Name:        "alpha-router",
					Summary:     "Atomic file updates using sk-proj-1234567890abcdefghijklmnop.",
					MemberCount: 42,
				}},
			},
		},
	}
	catalog := []skill.Skill{{Name: "systematic-debugging", Description: "debug by evidence", Tags: []string{"debug"}, Base: "---\nname: systematic-debugging\n---\n\n## Core Rules\n- read the log\n"}}
	threads := []trace.Thread{
		{ID: "t-work", SpaceID: "work", Messages: frictionMessages()},
		{ID: "t-home", SpaceID: "home", Messages: frictionMessages()},
	}
	if _, err := runner.Run(context.Background(), threads, catalog, "work", "test-model"); err != nil {
		t.Fatalf("Run: %v", err)
	}

	workPayload := bySpace["work"]
	crystals, ok := workPayload["mem_crystals"].([]any)
	if !ok || len(crystals) != 1 {
		t.Fatalf("stage 2 work bucket missing mem_crystals: %+v", workPayload)
	}
	crystalRow := crystals[0].(map[string]any)
	if crystalRow["id"] != "cr-1" || strings.Contains(crystalRow["body"].(string), "sk-proj-1234567890abcdefghijklmnop") {
		t.Fatalf("mem_crystals lost id or leaked secret: %+v", crystalRow)
	}
	if srcIDs, _ := crystalRow["source_ids"].([]any); len(srcIDs) != 2 {
		t.Fatalf("mem_crystals lost provenance source_ids: %+v", crystalRow)
	}

	communities, ok := workPayload["mem_communities"].([]any)
	if !ok || len(communities) != 1 {
		t.Fatalf("stage 2 work bucket missing mem_communities: %+v", workPayload)
	}
	commRow := communities[0].(map[string]any)
	if commRow["id"] != "comm-1" || strings.Contains(commRow["summary"].(string), "sk-proj-1234567890abcdefghijklmnop") {
		t.Fatalf("mem_communities lost id or leaked secret: %+v", commRow)
	}

	// Another space must never borrow work's crystals or communities.
	homePayload := bySpace["home"]
	if _, leaked := homePayload["mem_crystals"]; leaked {
		t.Fatalf("home bucket borrowed work mem_crystals: %+v", homePayload)
	}
	if _, leaked := homePayload["mem_communities"]; leaked {
		t.Fatalf("home bucket borrowed work mem_communities: %+v", homePayload)
	}
}

// noStage fails the test if Stage 2 is reached: a case that expects zero clusters
// must stop after Stage 1, and a silent second call would still cost money.
func noStage(t *testing.T) StageFunc {
	t.Helper()
	return func(context.Context, string, string, string) (json.RawMessage, error) {
		t.Fatal("stage 2 must not run for this case")
		return nil, nil
	}
}

func frictionMessages() []trace.Message {
	return []trace.Message{
		{Index: 0, Role: trace.RoleUser, Content: "帮我修一下 CI 失败"},
		{Index: 1, Role: trace.RoleAssistant, Content: "[Tool: bash]"},
		{Index: 2, Role: trace.RoleTool, ToolName: "bash", IsError: true, Content: "fatal error: all goroutines are asleep - deadlock!"},
		{Index: 3, Role: trace.RoleAssistant, Content: "[Tool: bash]"},
		{Index: 4, Role: trace.RoleTool, ToolName: "bash", IsError: true, Content: "fatal error: sync: unlock of unlocked mutex"},
		{Index: 5, Role: trace.RoleUser, Content: "别猜了，先看日志"},
	}
}

func clusterReply() string {
	return `{"clusters":[{"cluster_id":"fc_001","space_id":"work","friction_category":"tool_error_loop","tech_stack":["go"],
		"occurrences":1,"severity":"high","summary":"debugging loop",
		"evidences":[{"source_adapter":"opencode","thread_id":"t1","message_range":[2,4],
		"timestamp":"2026-11-26T01:00:00Z","tool_error_count":2,"verbatim_quote":"fatal error: all goroutines are asleep - deadlock!"}]}]}`
}
