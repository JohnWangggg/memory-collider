package mem

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The five-step read pipeline (设计规格 FR-2) has to survive a real server: the text
// body is JSON inside a text block, the optional fields are pointers, and a Space
// with no briefing must not look like a failed read. This file pins those edges.

func TestListSpacesReadsInstructionsAndUsage(t *testing.T) {
	server := toolServer(t, map[string]string{
		ToolListSpaces: `{"status":"success","spaces":[
			{"id":"work","key":"work","name":"Work","aliases":["w"],"description":null,"instructions":"Always answer in Chinese.",
			 "defaultRetrievalMode":"strict","usage":{"memories":12,"threads":3,"hasWorkingMemory":true}},
			{"id":"default","key":"default","name":"Default","aliases":[],"description":"general","instructions":null,
			 "defaultRetrievalMode":"spread","usage":{"memories":566,"threads":841}}]}`,
	})
	spaces, err := ListSpaces(context.Background(), New(server.URL, "Memory Collider", "default", 5))
	if err != nil {
		t.Fatalf("ListSpaces: %v", err)
	}
	if len(spaces) != 2 || spaces[0].ID != "default" || spaces[1].ID != "work" {
		t.Fatalf("spaces must be sorted by id: %+v", spaces)
	}
	work := spaces[1]
	if work.Instructions != "Always answer in Chinese." || work.RetrievalMode != "strict" {
		t.Fatalf("instructions and mode lost: %+v", work)
	}
	if work.Memories != 12 || work.Threads != 3 || !work.HasWorkingMemory {
		t.Fatalf("usage counters lost: %+v", work)
	}
	// A null instructions field is "none", and a null description must not panic.
	if spaces[0].Instructions != "" || spaces[0].Description != "general" {
		t.Fatalf("null handling wrong: %+v", spaces[0])
	}
}

func TestSpaceProfileNeedsAReplyWithASpace(t *testing.T) {
	server := toolServer(t, map[string]string{ToolGetSpaceProfile: `{"status":"success"}`})
	_, err := SpaceProfile(context.Background(), New(server.URL, "Memory Collider", "default", 5), "work")
	if err == nil || !strings.Contains(err.Error(), "no space") {
		t.Fatalf("a reply without a space must fail loudly, got %v", err)
	}
}

func TestReadWorkingMemoryDistinguishesMissingFromFailed(t *testing.T) {
	server := toolServer(t, map[string]string{
		ToolReadWorkingMemory: `{"exists":false,"content":"","date":"2026-11-27"}`,
	})
	briefing, err := ReadWorkingMemory(context.Background(), New(server.URL, "Memory Collider", "default", 5), "work", "2026-11-27")
	if err != nil {
		t.Fatalf("a missing briefing is not an error: %v", err)
	}
	if briefing.Exists || briefing.SpaceID != "work" || briefing.Date != "2026-11-27" {
		t.Fatalf("missing briefing reported wrong: %+v", briefing)
	}
}

func TestFindSkillsRejectsAnEmptyQueryBeforeTheNetwork(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()
	_, err := FindSkills(context.Background(), New(server.URL, "Memory Collider", "default", 5), "  ", 3)
	if err == nil || !strings.Contains(err.Error(), "needs a query") {
		t.Fatalf("an empty query is a caller bug: %v", err)
	}
	if calls != 0 {
		t.Fatalf("the network must not be touched for a caller bug, got %d call(s)", calls)
	}
}

func TestFindSkillsReadsMatches(t *testing.T) {
	server := toolServer(t, map[string]string{
		ToolFindSkills: `{"matches":[{"id":"skill_1","name":"debug","description":"read the log first","triggers":["报错"]}]}`,
	})
	matches, err := FindSkills(context.Background(), New(server.URL, "Memory Collider", "default", 5), "debug a build failure", 3)
	if err != nil {
		t.Fatalf("FindSkills: %v", err)
	}
	if len(matches) != 1 || matches[0].Name != "debug" || len(matches[0].Triggers) != 1 {
		t.Fatalf("matches lost: %+v", matches)
	}
}

func TestListCrystalsReadsTheRetainedSet(t *testing.T) {
	server := toolServer(t, map[string]string{
		ToolListCrystals: `{"total":1,"crystals":[{"id":"c1","title":"no guessing","space_id":"work","body":"read evidence","archived":false}]}`,
	})
	crystals, err := ListCrystals(context.Background(), New(server.URL, "Memory Collider", "default", 5), "work", 5)
	if err != nil {
		t.Fatalf("ListCrystals: %v", err)
	}
	if len(crystals) != 1 || crystals[0].Title != "no guessing" || crystals[0].Archived {
		t.Fatalf("crystals lost: %+v", crystals)
	}
}

func TestReadToolsRejectAnEmptyTextBody(t *testing.T) {
	server := toolServer(t, map[string]string{ToolListSpaces: ``})
	_, err := ListSpaces(context.Background(), New(server.URL, "Memory Collider", "default", 5))
	if err == nil || !strings.Contains(err.Error(), "carries no text") {
		t.Fatalf("an empty carrier must fail, got %v", err)
	}
}

// toolServer answers initialize and tools/call, replying with the body registered for
// each tool name inside the MCP text envelope. A tool with no registered body answers
// an empty text block so the "no text" path is reachable.
func toolServer(t *testing.T, bodies map[string]string) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Method string `json:"method"`
			Params struct {
				Name string `json:"name"`
			} `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode: %v", err)
			return
		}
		w.Header().Set("content-type", "text/event-stream")
		if body.Method == "initialize" {
			w.Header().Set("mcp-session-id", "sess-1")
			_, _ = w.Write([]byte("data: {\"jsonrpc\":\"2.0\",\"id\":1,\"result\":{\"protocolVersion\":\"2025-06-18\"}}\n"))
			return
		}
		text := bodies[body.Params.Name]
		payload, err := json.Marshal(text)
		if err != nil {
			t.Errorf("marshal: %v", err)
			return
		}
		reply := `{"jsonrpc":"2.0","id":2,"result":{"isError":false,"content":[{"type":"text","text":` + string(payload) + `}]}}`
		_, _ = w.Write([]byte("data: " + reply + "\n"))
	}))
	t.Cleanup(server.Close)
	return server
}
