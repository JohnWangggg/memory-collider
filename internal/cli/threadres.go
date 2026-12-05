package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/johnwangggg/memory-collider/internal/mem"
	"github.com/johnwangggg/memory-collider/internal/paths"
)

// threadMapPath caches Mem storage-id → native thread id resolution: the
// mapping is immutable, so one MCP round trip per thread ever.
func threadMapPath(home string) string {
	return filepath.Join(home, "state", "thread_map.json")
}

func loadThreadMap(home string) map[string]string {
	out := map[string]string{}
	data, err := os.ReadFile(threadMapPath(home))
	if err == nil {
		_ = json.Unmarshal(data, &out)
	}
	return out
}

func saveThreadMap(home string, m map[string]string) {
	data, _ := json.Marshal(m)
	_ = paths.WriteSecretFile(threadMapPath(home), data)
}

// nativeThreadID converts a Mem storage id into the source system's own thread
// id (omp-…, claude-code-…) through one bounded MCP call, cached on disk.
func nativeThreadID(ctx context.Context, client *mem.Client, home, storageID string) string {
	cache := loadThreadMap(home)
	if cached, ok := cache[storageID]; ok {
		return cached
	}
	raw, err := client.CallTool(ctx, "thread_fetch_messages", map[string]any{"thread_id": storageID, "limit": 1})
	if err != nil {
		return ""
	}
	var envelope struct {
		Result struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"result"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return ""
	}
	for _, c := range envelope.Result.Content {
		var body struct {
			ThreadID string `json:"thread_id"`
		}
		if err := json.Unmarshal([]byte(c.Text), &body); err == nil && body.ThreadID != "" {
			cache[storageID] = body.ThreadID
			saveThreadMap(home, cache)
			return body.ThreadID
		}
	}
	return ""
}

// resolveNativeThreadProject maps a native thread id to the project directory
// the session ran in, using only the local session stores. claude_code's own
// records carry an authoritative cwd field; omp attributes through the encoded
// parent directory, verified against the filesystem because the encoding is
// lossy. Anything unverifiable resolves empty — a wrong project is worse than
// none.
func resolveNativeThreadProject(nativeID string) string {
	uuid := ""
	var claude bool
	switch {
	case strings.HasPrefix(nativeID, "claude-code-"):
		uuid = strings.TrimPrefix(nativeID, "claude-code-")
		claude = true
	case strings.HasPrefix(nativeID, "omp-"):
		uuid = strings.TrimPrefix(nativeID, "omp-")
	default:
		return ""
	}
	if i := strings.Index(uuid, "/"); i >= 0 {
		uuid = uuid[:i] // subagent transcripts share the parent session's project
	}
	homeDir, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	if claude {
		matches, _ := filepath.Glob(filepath.Join(homeDir, ".claude", "projects", "*", uuid+"*.jsonl"))
		for _, match := range matches {
			if cwd := readClaudeCWD(match); cwd != "" {
				return cwd
			}
		}
		return ""
	}
	matches, _ := filepath.Glob(filepath.Join(homeDir, ".omp", "agent", "sessions", "*", "*"+uuid+"*"))
	for _, match := range matches {
		encoded := filepath.Base(filepath.Dir(match))
		if decoded := decodeSessionDir(encoded); decoded != "" {
			return decoded
		}
	}
	return ""
}

// readClaudeCWD extracts the authoritative cwd from the session's own records.
func readClaudeCWD(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	// Only the first lines are needed; cwd appears early and identically throughout.
	head := string(data)
	if len(head) > 20000 {
		head = head[:20000]
	}
	for _, line := range strings.Split(head, "\n") {
		var rec struct {
			CWD string `json:"cwd"`
		}
		if err := json.Unmarshal([]byte(line), &rec); err == nil && rec.CWD != "" {
			return rec.CWD
		}
	}
	return ""
}

// decodeSessionDir reverses the dash encoding by greedy filesystem walk. The
// encoding is inherently ambiguous — both the path separator and dashes inside
// names flatten to "-" — so naive replacement decodes a dashed name like "some-cool-project" into a
// path that never existed. Greedy longest-match against real directories is
// the only correct inverse: whatever decodes to a real directory wins, and
// anything unverifiable is not attribution.
func decodeSessionDir(encoded string) string {
	parts := strings.Split(encoded, "-")
	if len(parts) == 0 || parts[0] != "" {
		return "" // every encoded path starts with a leading dash
	}
	segments := []string{}
	for _, p := range parts[1:] {
		if p != "" {
			segments = append(segments, p)
		}
	}
	homeDir, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	for _, anchor := range []string{homeDir, "/"} {
		if resolved := greedyResolve(anchor, segments); resolved != "" {
			return resolved
		}
	}
	return ""
}

// greedyResolve consumes segments against the filesystem, longest match first,
// so a dashed directory name is preferred over a deeper decoded path. Returns
// the resolved directory only when every segment is consumed.
func greedyResolve(dir string, segments []string) string {
	if len(segments) == 0 {
		if info, err := os.Stat(dir); err == nil && info.IsDir() {
			return dir
		}
		return ""
	}
	for width := len(segments); width >= 1; width-- {
		candidate := filepath.Join(dir, strings.Join(segments[:width], "-"))
		if info, err := os.Stat(candidate); err == nil && info.IsDir() {
			if rest := greedyResolve(candidate, segments[width:]); rest != "" {
				return rest
			}
		}
	}
	return ""
}

var _ = fmt.Sprint
