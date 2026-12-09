package cli

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/johnwangggg/memory-collider/internal/mem"
)

func setupSynthesizeHome(t *testing.T, llmURL string, isLocal bool, privacySpaces []string) (home string, targetPath string, inputPath string) {
	t.Helper()
	t.Setenv("SYNTH_TEST_KEY", "test-key")
	home = t.TempDir()
	targetPath = filepath.Join(home, "AGENTS.md")
	if err := os.WriteFile(targetPath, []byte("# Existing Rules\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	privYAML := "[]"
	if len(privacySpaces) > 0 {
		var quoted []string
		for _, s := range privacySpaces {
			quoted = append(quoted, `"`+s+`"`)
		}
		privYAML = "[" + strings.Join(quoted, ", ") + "]"
	}

	localFlag := "false"
	if isLocal {
		localFlag = "true"
	}

	cfg := `version: "2"
gateways:
  judge:
    provider: openai_compatible
    base_url: "` + llmURL + `"
    api_key: "${SYNTH_TEST_KEY}"
    model: "test-model"
    is_local: ` + localFlag + `
    timeout_sec: 10
routing:
  trace_extractor: judge
  collision_engine: judge
  privacy_spaces: ` + privYAML + `
  privacy_fail_closed: true
  budgets:
    min_confidence: 0.7
redaction:
  builtin_secrets: true
  entropy_detection: false
scopes:
  global:
    targets:
      - type: agents_md
        path: "` + filepath.ToSlash(targetPath) + `"
`
	if err := os.WriteFile(filepath.Join(home, "config.yaml"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}

	snap := mem.GraphSnapshot{
		SpaceID: "engineering",
		Communities: []mem.Community{
			{ID: "comm-aurora", Name: "aurora-ios", Summary: "Atomic config writes and fail-closed auth."},
			{ID: "comm-borealis", Name: "borealis-api", Summary: "Transactional manifests and fail-closed gates."},
			{ID: "comm-cobalt", Name: "cobalt-cli", Summary: "Atomic temp-file rename with manifest."},
		},
		Crystals: []mem.Crystal{
			{ID: "crys-1", Title: "Atomic manifest writes", SpaceID: "engineering", Body: "Stage writes via temp file + rename + manifest."},
			{ID: "crys-2", Title: "Fail-closed boundary checks", SpaceID: "engineering", Body: "Never discard boundary predicate return values."},
		},
		Bridges: []mem.BridgeNode{
			{ID: "bridge-1", Name: "atomic-write", CommunitiesBridged: 3},
		},
	}
	rawSnap, err := json.Marshal(snap)
	if err != nil {
		t.Fatal(err)
	}
	inputPath = filepath.Join(home, "snapshot.json")
	if err := os.WriteFile(inputPath, rawSnap, 0o600); err != nil {
		t.Fatal(err)
	}
	return home, targetPath, inputPath
}

func mockSynthesizeLLMServer(t *testing.T, contentJSON string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		resp := map[string]any{
			"choices": []map[string]any{
				{"message": map[string]any{"content": contentJSON}},
			},
			"usage": map[string]any{"prompt_tokens": 120, "completion_tokens": 80, "total_tokens": 200},
		}
		_ = json.NewEncoder(w).Encode(resp)
	}))
}

func runCLIForTest(args ...string) (stdout, stderr string, err error) {
	cmd := NewRootCmd()
	var outBuf, errBuf bytes.Buffer
	cmd.SetOut(&outBuf)
	cmd.SetErr(&errBuf)
	cmd.SetArgs(args)
	err = cmd.Execute()
	return outBuf.String(), errBuf.String(), err
}

func TestSynthesizeDryRunAdoptAndRollback(t *testing.T) {
	llmJSON := `{
		"candidates": [
			{
				"slug": "atomic-manifest-writes",
				"title": "Atomic Manifest Writes",
				"description": "Stage multi-file writes via temporary files and a unified rollback manifest.",
				"scope": "global",
				"tags": ["reliability"],
				"triggers": ["When updating multiple configuration or target files"],
				"hard_checks": ["Rename temporary files atomically", "Record pre-image hashes in one manifest"],
				"failure_modes": ["Interrupted runs leave half-written state"],
				"provenance": [
					{"project": "aurora-ios", "community_id": "comm-aurora", "crystal_id": "crys-1"},
					{"project": "cobalt-cli", "community_id": "comm-cobalt", "crystal_id": "crys-1"}
				]
			},
			{
				"slug": "leaked-project-rule",
				"title": "Leaked Rule",
				"description": "Keep com.aurora.ios.app color #1A2B3C.",
				"scope": "global",
				"triggers": ["When styling"],
				"hard_checks": ["Check #1A2B3C"],
				"provenance": [
					{"project": "aurora-ios", "community_id": "comm-aurora", "crystal_id": "crys-1"},
					{"project": "borealis-api", "community_id": "comm-borealis", "crystal_id": "crys-2"}
				]
			}
		]
	}`
	srv := mockSynthesizeLLMServer(t, llmJSON)
	defer srv.Close()

	home, targetPath, inputPath := setupSynthesizeHome(t, srv.URL, true, nil)

	// 1. Non-interactive --adopt without --yes must refuse with exit code 2.
	_, _, err := runCLIForTest("--home", home, "synthesize", "--input", inputPath, "--adopt", "--json")
	if err == nil || exitStatus(io.Discard, err) != 2 || !strings.Contains(err.Error(), "human review") {
		t.Fatalf("expected exit code 2 human review refusal, got err=%v", err)
	}

	// 2. --adopt --dry-run --json previews without touching canonical or target.
	stdout, _, err := runCLIForTest("--home", home, "synthesize", "--input", inputPath, "--adopt", "--dry-run", "--json")
	if err != nil {
		t.Fatalf("dry-run failed: %v", err)
	}
	var dryOut synthesizeJSONOutput
	if err := json.Unmarshal([]byte(stdout), &dryOut); err != nil {
		t.Fatalf("invalid dry-run JSON: %v\n%s", err, stdout)
	}
	if len(dryOut.GlobalCandidates) != 1 || len(dryOut.Rejected) != 1 {
		t.Fatalf("expected 1 global and 1 rejected, got global=%d rejected=%d", len(dryOut.GlobalCandidates), len(dryOut.Rejected))
	}
	if dryOut.Adopted == nil || !dryOut.Adopted.DryRun || len(dryOut.Adopted.Skills) != 1 {
		t.Fatalf("unexpected dry-run adopt summary: %+v", dryOut.Adopted)
	}
	canonicalSkill := filepath.Join(home, "canonical", "global", "atomic-manifest-writes", "SKILL.md")
	if _, statErr := os.Stat(canonicalSkill); !os.IsNotExist(statErr) {
		t.Fatalf("dry-run wrote canonical file %s", canonicalSkill)
	}

	// 3. --adopt --yes --json writes canonical skill, compiles target, and emits rollback stamp.
	stdout, _, err = runCLIForTest("--home", home, "synthesize", "--input", inputPath, "--adopt", "--yes", "--json")
	if err != nil {
		t.Fatalf("adopt --yes failed: %v", err)
	}
	var adoptOut synthesizeJSONOutput
	if err := json.Unmarshal([]byte(stdout), &adoptOut); err != nil {
		t.Fatalf("invalid adopt JSON: %v\n%s", err, stdout)
	}
	if adoptOut.Adopted == nil || adoptOut.Adopted.Stamp == "" {
		t.Fatalf("expected non-empty rollback stamp, got %+v", adoptOut.Adopted)
	}
	if _, statErr := os.Stat(canonicalSkill); statErr != nil {
		t.Fatalf("expected canonical skill on disk: %v", statErr)
	}
	afterTarget, err := os.ReadFile(targetPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(afterTarget), "atomic-manifest-writes") {
		t.Fatalf("expected compiled skill in %s, got:\n%s", targetPath, string(afterTarget))
	}

	// 4. collider rollback <stamp> restores both canonical and target cleanly.
	if _, _, err := runCLIForTest("--home", home, "rollback", adoptOut.Adopted.Stamp); err != nil {
		t.Fatalf("rollback %s failed: %v", adoptOut.Adopted.Stamp, err)
	}
	if _, statErr := os.Stat(canonicalSkill); !os.IsNotExist(statErr) {
		t.Fatalf("rollback left canonical skill behind: %s", canonicalSkill)
	}
	restoredTarget, err := os.ReadFile(targetPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(restoredTarget) != "# Existing Rules\n" {
		t.Fatalf("rollback did not restore target %s; got:\n%s", targetPath, string(restoredTarget))
	}
}

func TestSynthesizePrivacyFailClosedCLI(t *testing.T) {
	called := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called++
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	// Remote gateway (isLocal=false) + "engineering" in privacy_spaces => exit code 2, 0 HTTP calls.
	home, _, inputPath := setupSynthesizeHome(t, srv.URL, false, []string{"engineering"})
	_, _, err := runCLIForTest("--home", home, "synthesize", "--input", inputPath, "--json")
	if err == nil || exitStatus(io.Discard, err) != 2 || !strings.Contains(strings.ToLower(err.Error()), "privacy space") {
		t.Fatalf("expected exit code 2 privacy fail-closed error, got err=%v", err)
	}
	if called != 0 {
		t.Fatalf("remote LLM was called %d times despite privacy gate", called)
	}
}
