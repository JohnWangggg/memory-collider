package trace

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"sort"
	"strings"
)

// DedupeNote records one merge so a report can explain why the thread count fell.
type DedupeNote struct {
	Key    string `json:"key"`
	Kept   string `json:"kept"`
	Merged string `json:"merged"`
	Reason string `json:"reason"`
}

var uuidPattern = regexp.MustCompile(`[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}`)

// openCodeSessionPattern matches opencode's session token (`ses_<base62>`). It is not
// UUID-shaped, and the two adapters disagree on its case: the SQLite store keeps the
// minted mixed case while Nowledge Mem stores it lowercased. Folding on the token
// itself is what stops one session being read — and paid for — twice.
var openCodeSessionPattern = regexp.MustCompile(`ses_[0-9a-zA-Z]{10,}`)

// CanonicalSessionKey is the cross-source identity of one session (设计规格 FR-2).
// A session UUID found in the thread id wins, because both adapters carry it:
// Nowledge Mem stores `omp-<uuid>` / `cursor-<uuid>` and Claude Code names its
// JSONL `<uuid>.jsonl`. Without one, the key falls back to the first user message
// plus a coarse time bucket, so the same conversation recorded twice still folds.
func CanonicalSessionKey(thread Thread) string {
	if match := uuidPattern.FindString(thread.ID); match != "" {
		return "session:" + strings.ToLower(match)
	}
	if match := openCodeSessionPattern.FindString(thread.ID); match != "" {
		return "session:" + strings.ToLower(match)
	}
	if match := uuidPattern.FindString(thread.ProjectHint); match != "" {
		return "session:" + strings.ToLower(match)
	}
	first := firstUserMessage(thread)
	if first == "" {
		first = firstMessage(thread)
	}
	// Whitespace is stripped rather than collapsed: CJK has no word boundary, so
	// "帮我 看下 CI" and "帮我看下 CI" are the same session, not two.
	digest := sha256.Sum256([]byte(strings.Join(strings.Fields(strings.ToLower(first)), "")))
	key := "content:" + hex.EncodeToString(digest[:8])
	if bucket := timeBucket(thread.Timestamp); bucket != "" {
		key += "@" + bucket
	}
	return key
}

// timeBucket truncates a timestamp to the minute, which is the coarsest window that
// still separates two different sessions started within the same hour.
func timeBucket(raw string) string {
	if len(raw) < 16 {
		return ""
	}
	trimmed := raw[:16]
	if _, err := parseTime(raw); err != nil {
		return ""
	}
	return trimmed
}

func firstUserMessage(thread Thread) string {
	for _, msg := range thread.Messages {
		if msg.Role == RoleUser && strings.TrimSpace(msg.Content) != "" {
			return msg.Content
		}
	}
	return ""
}

func firstMessage(thread Thread) string {
	for _, msg := range thread.Messages {
		if strings.TrimSpace(msg.Content) != "" {
			return msg.Content
		}
	}
	return ""
}

// Dedupe folds threads that name the same session, keeping the Nowledge Mem copy as
// the base for its Space metadata and taking the local copy's tool results, because
// the Mem adapter sees flattened text and the JSONL sees `is_error` (设计规格 FR-2
// 跨源强制去重). It is stable: order follows the first occurrence of each key.
func Dedupe(threads []Thread) ([]Thread, []DedupeNote) {
	seen := map[string]int{}
	var kept []Thread
	var notes []DedupeNote

	for _, thread := range threads {
		key := CanonicalSessionKey(thread)
		index, ok := seen[key]
		if !ok {
			seen[key] = len(kept)
			kept = append(kept, thread)
			continue
		}
		var merged bool
		kept[index], merged, notes = mergeThreads(kept[index], thread, key, notes)
		// A refused merge (the sources disagree on the Space) leaves the duplicate in
		// place on purpose: dropping it would review one Space's text under the
		// other's permission. The caller keeps both and the note says why.
		if !merged {
			kept = append(kept, thread)
		}
	}
	sort.SliceStable(notes, func(i, j int) bool { return notes[i].Key < notes[j].Key })
	return kept, notes
}

// mergeThreads folds `other` into `base`. The bool reports whether a merge
// happened: a refusal must leave both threads standing, because the fields that
// made them conflict are the ones the privacy gate acts on.
func mergeThreads(base, other Thread, key string, notes []DedupeNote) (Thread, bool, []DedupeNote) {
	// Two adapters disagree on which Space a session lives in. Picking either one
	// would let a thread from a blocked Space be reviewed under an allowed name, so
	// the merge is refused: the duplicate costs a round trip, the leak costs the
	// privacy gate.
	if base.SpaceID != "" && other.SpaceID != "" && base.SpaceID != other.SpaceID {
		return base, false, append(notes, DedupeNote{Key: key, Kept: base.ID, Merged: other.ID,
			Reason: "not merged: the sources disagree on the Space (" + base.SpaceID + " vs " + other.SpaceID + ")"})
	}

	// Same session, two sources. Keep `base`'s identity and Space metadata, and take
	// whichever message list knows which turns actually failed: a flattened transcript
	// (Nowledge Mem) can only infer failures, while the local stores record them.
	// Appending both would duplicate every turn, since the encodings differ.
	merged := base
	merged.SpaceID = firstNonEmpty(base.SpaceID, other.SpaceID)
	merged.Title = firstNonEmpty(base.Title, other.Title)
	// A local adapter knows the working directory; a Mem thread only carries a prose
	// title. Taking the non-empty hint is what keeps a merged session attributable.
	merged.ProjectHint = firstNonEmpty(base.ProjectHint, other.ProjectHint)
	if base.Source == other.Source {
		// The same adapter read the session twice (two pages, two runs). Appending the
		// turns it does not already have is exact here, because both sides encode the
		// same way.
		merged.Messages = appendUnique(base.Messages, other.Messages)
		notes = append(notes, DedupeNote{Key: key, Kept: base.ID, Merged: other.ID,
			Reason: "same session seen twice with the same evidence; merged unique turns"})
		return merged, true, notes
	}
	// Two adapters, one session. Their encodings differ, so appending would duplicate
	// every turn; keep the copy that knows which turns failed, then the longer one.
	baseErrors, otherErrors := countErrors(base.Messages), countErrors(other.Messages)
	switch {
	case otherErrors > baseErrors, otherErrors == baseErrors && len(other.Messages) > len(base.Messages):
		merged.Messages = other.Messages
		notes = append(notes, DedupeNote{Key: key, Kept: base.ID, Merged: other.ID,
			Reason: "kept the space metadata, took the copy that knows which turns failed"})
	default:
		notes = append(notes, DedupeNote{Key: key, Kept: base.ID, Merged: other.ID,
			Reason: "kept the space metadata and the copy that knows which turns failed"})
	}
	return merged, true, notes
}

func countErrors(messages []Message) int {
	count := 0
	for _, msg := range messages {
		if msg.IsError {
			count++
		}
	}
	return count
}

// appendUnique adds messages not already present by (role, content). Indices are
// reassigned so the replay window and evidence refs stay consistent.
func appendUnique(base, extra []Message) []Message {
	seen := map[string]bool{}
	for _, msg := range base {
		seen[msg.Role+"\x00"+msg.Content] = true
	}
	out := base
	for _, msg := range extra {
		key := msg.Role + "\x00" + msg.Content
		if seen[key] {
			continue
		}
		seen[key] = true
		msg.Index = len(out)
		out = append(out, msg)
	}
	return out
}
