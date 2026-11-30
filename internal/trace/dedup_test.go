package trace

import (
	"strings"
	"testing"
)

const sessionUUID = "01a17bef-76b1-7489-81ba-98c02a507474"

func memThread() Thread {
	return Thread{
		ID:      "omp-" + sessionUUID,
		Source:  "nowledge_mem",
		SpaceID: "default",
		// A Mem thread carries a prose title and no directory: the title names the
		// work, and nothing in this adapter knows where it happened.
		Title: "长任务：修 curl 超时",
		Messages: []Message{
			{Index: 0, Role: RoleUser, Content: "curl 挂了帮我看看"},
			{Index: 1, Role: RoleAssistant, Content: "[tool_call:bash] curl https://10.4.5.6/x"},
			{Index: 2, Role: RoleTool, Content: "curl: (7) Failed to connect to 10.4.5.6 port 443", ToolName: "bash"},
			{Index: 3, Role: RoleUser, Content: "别猜了，先看日志"},
		},
	}
}

func localThread() Thread {
	return Thread{
		ID:     "claude-code-" + sessionUUID,
		Source: "claude_code",
		Messages: []Message{
			{Index: 0, Role: RoleUser, Content: "curl 挂了帮我看看"},
			{Index: 1, Role: RoleAssistant, Content: "[tool_call:bash] curl https://10.4.5.6/x", ToolName: "bash"},
			{Index: 2, Role: RoleTool, Content: "curl: (7) Failed to connect to 10.4.5.6 port 443", ToolName: "tu_1", IsError: true},
			{Index: 3, Role: RoleUser, Content: "别猜了，先看日志"},
		},
	}
}

func TestCanonicalKeyPrefersTheSessionUUID(t *testing.T) {
	if got := CanonicalSessionKey(memThread()); got != "session:"+sessionUUID {
		t.Fatalf("mem key = %q", got)
	}
	if got := CanonicalSessionKey(localThread()); got != "session:"+sessionUUID {
		t.Fatalf("local key = %q, want the same session key", got)
	}
}

func TestCanonicalKeyFallsBackToContentAndTime(t *testing.T) {
	anonymous := Thread{
		ID:        "scraped-1",
		Timestamp: "2026-11-26T12:31:07Z",
		Messages:  []Message{{Index: 0, Role: RoleUser, Content: "  帮我   看下 CI  "}},
	}
	key := CanonicalSessionKey(anonymous)
	if !strings.HasPrefix(key, "content:") || !strings.HasSuffix(key, "@2026-11-26T12:31") {
		t.Fatalf("fallback key = %q", key)
	}
	// Whitespace must not change identity.
	anonymous.Messages[0].Content = "帮我看下 CI"
	if CanonicalSessionKey(anonymous) != key {
		t.Fatal("whitespace changed the canonical key")
	}
	// A different minute is a different session.
	anonymous.Timestamp = "2026-11-26T12:32:00Z"
	if CanonicalSessionKey(anonymous) == key {
		t.Fatal("the time bucket did not separate two sessions")
	}
}

func TestDedupeKeepsMemSpaceAndLocalToolErrors(t *testing.T) {
	merged, notes := Dedupe([]Thread{memThread(), localThread()})
	if len(merged) != 1 {
		t.Fatalf("merged %d threads, want 1", len(merged))
	}
	if len(notes) != 1 || notes[0].Merged != "claude-code-"+sessionUUID {
		t.Fatalf("notes = %+v", notes)
	}
	got := merged[0]
	if got.ID != "omp-"+sessionUUID {
		t.Fatalf("kept %q, want the Nowledge Mem thread for its Space metadata", got.ID)
	}
	if got.SpaceID != "default" {
		t.Fatalf("lost the Space: %+v", got)
	}
	// The Mem adapter carries a prose title and no directory; the local adapter
	// carries the directory. Neither is invented on the other's behalf.
	if got.Title != "长任务：修 curl 超时" {
		t.Fatalf("lost the Mem title: %q", got.Title)
	}
	if got.ProjectHint != "" {
		t.Fatalf("project hint = %q, want empty: neither source knew a directory", got.ProjectHint)
	}
	errors := countErrors(got.Messages)
	if errors != 1 {
		t.Fatalf("tool errors kept = %d, want 1 from the JSONL side", errors)
	}
	for _, msg := range got.Messages {
		if msg.IsError && msg.ToolName != "tu_1" {
			t.Fatalf("kept the wrong error turn: %+v", msg)
		}
	}
}

func TestDedupeIsStableAndKeepsUnrelatedThreads(t *testing.T) {
	other := Thread{ID: "omp-ffffffff-0000-1111-2222-333333333333", Source: "nowledge_mem",
		Messages: []Message{{Index: 0, Role: RoleUser, Content: "unrelated"}}}
	merged, notes := Dedupe([]Thread{memThread(), other, localThread()})
	if len(merged) != 2 || len(notes) != 1 {
		t.Fatalf("merged=%d notes=%d", len(merged), len(notes))
	}
	if merged[0].ID != "omp-"+sessionUUID || merged[1].ID != other.ID {
		t.Fatalf("order changed: %q then %q", merged[0].ID, merged[1].ID)
	}
	for _, msg := range merged[0].Messages {
		if msg.Index < 0 {
			t.Fatalf("index not reassigned: %+v", msg)
		}
	}
}

func TestDedupeOfTheSameAdapterAppendsOnlyNewTurns(t *testing.T) {
	first := memThread()
	second := memThread()
	second.Messages = append(second.Messages, Message{Index: 4, Role: RoleUser, Content: "还是报错"})
	merged, notes := Dedupe([]Thread{first, second})
	if len(merged) != 1 || len(notes) != 1 {
		t.Fatalf("merged=%d notes=%d", len(merged), len(notes))
	}
	if len(merged[0].Messages) != 5 {
		t.Fatalf("messages = %d, want 4 + 1 unique", len(merged[0].Messages))
	}
	if notes[0].Reason != "same session seen twice with the same evidence; merged unique turns" {
		t.Fatalf("reason = %q", notes[0].Reason)
	}
}

func TestCanonicalKeyFoldsOpenCodeSessionTokensRegardlessOfCase(t *testing.T) {
	mem := Thread{ID: "opencode-ses_1d546e549ffedkcmrgapuorrtn", Source: "nowledge_mem"}
	local := Thread{ID: "opencode-ses_1d546e549ffeDkcmRGapUORRtn", Source: "opencode"}
	if CanonicalSessionKey(mem) != CanonicalSessionKey(local) {
		t.Fatalf("keys differ: %q vs %q", CanonicalSessionKey(mem), CanonicalSessionKey(local))
	}
	if CanonicalSessionKey(mem) != "session:"+strings.ToLower("ses_1d546e549ffeDkcmRGapUORRtn") {
		t.Fatalf("key = %q", CanonicalSessionKey(mem))
	}
	merged, notes := Dedupe([]Thread{mem, local})
	if len(merged) != 1 || len(notes) != 1 {
		t.Fatalf("merged=%d notes=%d", len(merged), len(notes))
	}
}

func TestDedupePrefersTheCopyWithRealToolFailures(t *testing.T) {
	flat := Thread{ID: "opencode-ses_1d546e549ffeDkcmRGapUORRtn", Source: "nowledge_mem",
		SpaceID: "default",
		Messages: []Message{
			{Index: 0, Role: RoleUser, Content: "build 挂了"},
			{Index: 1, Role: RoleAssistant, Content: "[Tool: bash] go build ./..."},
		}}
	structured := Thread{ID: "opencode-ses_1d546e549ffedkcmrgapuorrtn", Source: "opencode",
		Messages: []Message{
			{Index: 0, Role: RoleUser, Content: "build 挂了"},
			{Index: 1, Role: RoleAssistant, Content: "[Tool: bash] go build ./...", ToolName: "bash"},
			{Index: 2, Role: RoleTool, Content: "# pkg/util\n./util.go:12: undefined: Foo", ToolName: "bash", IsError: true},
		}}
	merged, notes := Dedupe([]Thread{flat, structured})
	if len(merged) != 1 || len(notes) != 1 {
		t.Fatalf("merged=%d notes=%d", len(merged), len(notes))
	}
	if got := countErrors(merged[0].Messages); got != 1 {
		t.Fatalf("tool errors = %d, want the structured copy's 1", got)
	}
	if merged[0].SpaceID != "default" || merged[0].Source != "nowledge_mem" {
		t.Fatalf("lost the base identity: %+v", merged[0])
	}
}

func TestAPIBaseStripsTheMCPEndpoint(t *testing.T) {
	for raw, want := range map[string]string{
		"http://127.0.0.1:14242/mcp":     "http://127.0.0.1:14242",
		"http://127.0.0.1:14242/mcp/":    "http://127.0.0.1:14242",
		"http://127.0.0.1:14242":         "http://127.0.0.1:14242",
		"https://mem.example.com/v1/mcp": "https://mem.example.com",
	} {
		if got := apiBase(raw); got != want {
			t.Fatalf("apiBase(%q) = %q, want %q", raw, got, want)
		}
	}
}

func TestDedupeTakesTheDirectoryFromWhicheverSourceKnowsIt(t *testing.T) {
	mem := memThread()
	local := localThread()
	local.ProjectHint = "/Users/dev/project"
	merged, notes := Dedupe([]Thread{mem, local})
	if len(merged) != 1 || len(notes) != 1 {
		t.Fatalf("merged=%d notes=%d", len(merged), len(notes))
	}
	// The Mem copy is the base but has no directory; the local copy's path is the
	// only evidence of which project the session belonged to.
	if merged[0].ProjectHint != "/Users/dev/project" {
		t.Fatalf("project hint = %q, want the local copy's directory", merged[0].ProjectHint)
	}
	if merged[0].Title != "长任务：修 curl 超时" {
		t.Fatalf("title = %q, want the Mem title kept", merged[0].Title)
	}
}

func TestDedupeRefusesToMergeThreadsThatDisagreeOnTheSpace(t *testing.T) {
	// A Space is what the privacy gate acts on. Folding a thread from a locked
	// Space into an allowed one would review its text under the wrong permission,
	// so the merge is refused and both threads stay.
	mem := memThread()
	mem.SpaceID = "client-work"
	local := localThread()
	local.SpaceID = "default"
	merged, notes := Dedupe([]Thread{mem, local})
	if len(merged) != 2 {
		t.Fatalf("merged %d threads, want 2: a Space disagreement must not fold", len(merged))
	}
	if len(notes) != 1 || !strings.Contains(notes[0].Reason, "disagree on the Space") {
		t.Fatalf("the refusal must be reported: %+v", notes)
	}
	if merged[0].SpaceID != "client-work" || merged[1].SpaceID != "default" {
		t.Fatalf("both Spaces must survive: %q / %q", merged[0].SpaceID, merged[1].SpaceID)
	}
}

func TestDedupeTakesTheSpaceFromTheOnlyThreadThatHasOne(t *testing.T) {
	// An empty Space is "the adapter did not record one", not a different Space:
	// refusing here would keep a duplicate of every local session forever.
	mem := memThread()
	mem.SpaceID = ""
	local := localThread()
	local.SpaceID = "default"
	merged, _ := Dedupe([]Thread{mem, local})
	if len(merged) != 1 {
		t.Fatalf("merged %d threads, want 1", len(merged))
	}
	if merged[0].SpaceID != "default" {
		t.Fatalf("space = %q, want the only recorded one", merged[0].SpaceID)
	}
}
