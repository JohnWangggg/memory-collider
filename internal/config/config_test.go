package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/johnwangggg/memory-collider/internal/testutil"
)

func writeConfig(t *testing.T, body string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	return path
}

func TestDefaultRoundTripsAndValidates(t *testing.T) {
	home := t.TempDir()
	cfg := Default(home)
	path := filepath.Join(home, "config.yaml")
	if err := Save(cfg, path); err != nil {
		t.Fatalf("save: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	testutil.ExpectMode(t, info, 0o600)

	loaded, err := Load(path)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if problems := loaded.Validate(); HasErrors(problems) {
		t.Fatalf("default config has blocking problems: %v", problems)
	}
	if got := loaded.Gateways["local_mlx"].Model; got != "qwen3-32b-instruct" {
		t.Fatalf("local_mlx model = %q", got)
	}
}

func TestLoadRejectsUnknownField(t *testing.T) {
	path := writeConfig(t, "version: \"2\"\ngateways: {}\nnonsense_key: 1\n")
	if _, err := Load(path); err == nil {
		t.Fatal("unknown field must be a parse error so typos are not silently dropped")
	}
}

func TestValidateBlocksUnsafeConfig(t *testing.T) {
	cfg := Default(t.TempDir())
	cfg.Gateways["remote_smart"] = Gateway{
		Provider: "anthropic_compatible",
		BaseURL:  "https://gw.example.com/v1",
		APIKey:   "sk-literal-secret",
		Model:    "claude-sonnet-4-5",
	}
	cfg.Routing.PrivacyFailClosed = false
	cfg.Routing.CollisionEngine = "missing_gateway"
	cfg.Redaction.BuiltinSecrets = false

	problems := cfg.Validate()
	if !HasErrors(problems) {
		t.Fatal("expected blocking problems")
	}
	want := []string{
		"gateways.remote_smart.api_key",
		"routing.privacy_fail_closed",
		"routing.collision_engine",
		"redaction.builtin_secrets",
	}
	for _, field := range want {
		if !hasProblem(problems, field) {
			t.Errorf("missing problem for %s in %v", field, problems)
		}
	}
}

func TestValidateAcceptsEnvKeyAndFlagsUnpinnedGit(t *testing.T) {
	cfg := Default(t.TempDir())
	cfg.Upstreams = []Upstream{{Name: "superpowers", Type: "git", URL: "https://example.com/s.git"}}
	problems := cfg.Validate()
	if HasErrors(problems) {
		t.Fatalf("unexpected blocking problems: %v", problems)
	}
	if !hasProblem(problems, "upstreams[0].ref") {
		t.Fatalf("unpinned git ref must warn: %v", problems)
	}
}

func TestValidateRejectsDuplicateTargets(t *testing.T) {
	cfg := Default(t.TempDir())
	cfg.Scopes.Global.Targets = append(cfg.Scopes.Global.Targets, cfg.Scopes.Global.Targets[0])
	if !hasProblem(cfg.Validate(), "scopes.global.targets[3]") {
		t.Fatal("duplicate target must be reported")
	}
}

func TestExpandPath(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip("no home dir")
	}
	if got := ExpandPath("~/.claude/skills"); got != filepath.Join(home, ".claude/skills") {
		t.Fatalf("ExpandPath = %q", got)
	}
	if got := ExpandPath("/abs/path"); got != "/abs/path" {
		t.Fatalf("absolute path must pass through, got %q", got)
	}
}

func hasProblem(problems []Problem, field string) bool {
	for _, p := range problems {
		if strings.HasPrefix(p.Field, field) {
			return true
		}
	}
	return false
}

// A project target path is written relative to its repository (设计规格:
// `./AGENTS.md`). Resolving it against the process cwd would write the rule into
// whatever directory collider happened to run from, so the scope root is what decides.
func TestResolvedTargetsAnchorProjectPathsToTheRepository(t *testing.T) {
	cfg := Default(t.TempDir())
	root := filepath.Join(t.TempDir(), "go-crawler")
	cfg.Scopes.Projects = []ProjectScope{{
		ID:   "go-crawler",
		Root: root,
		Targets: []Target{
			{Type: "agents_md", Path: "./AGENTS.md", MaxTokens: 300},
			{Type: "cursor", Path: "./.cursor/rules"},
		},
	}}
	resolved := cfg.ResolvedTargets()
	var project []ResolvedTarget
	for _, target := range resolved {
		if target.Scope != "global" {
			project = append(project, target)
		}
	}
	if len(project) != 2 {
		t.Fatalf("got %d project targets, want 2: %+v", len(project), resolved)
	}
	if got, want := project[0].Resolved().Path, filepath.Join(root, "AGENTS.md"); got != want {
		t.Fatalf("agents_md path = %q, want %q", got, want)
	}
	if got, want := project[1].Resolved().Path, filepath.Join(root, ".cursor", "rules"); got != want {
		t.Fatalf("cursor path = %q, want %q", got, want)
	}
	// The configured path is untouched: resolution is a view, not a rewrite, so a
	// config round-trip cannot silently absolutise a portable path.
	if project[0].Path != "./AGENTS.md" {
		t.Fatalf("configured path was rewritten to %q", project[0].Path)
	}
}

func TestExpandPathInLeavesAbsoluteAndHomePathsAlone(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip("no home dir")
	}
	if got, want := ExpandPathIn("~/.claude/skills", "/repo"), filepath.Join(home, ".claude", "skills"); got != want {
		t.Fatalf("home path = %q, want %q", got, want)
	}
	if got := ExpandPathIn("/abs/skills", "/repo"); got != "/abs/skills" {
		t.Fatalf("absolute path = %q", got)
	}
	if got := ExpandPathIn("./AGENTS.md", ""); got != "./AGENTS.md" {
		t.Fatalf("global scope must not invent a root, got %q", got)
	}
	if got := ExpandPathIn("", "/repo"); got != "" {
		t.Fatalf("empty path = %q", got)
	}
}

// Only the same scope may write to a target. Promotion upward is the move 设计规格
// forbids; pushing global skills down would write into every configured repository
// on each apply.
func TestCoversAllowsOnlyTheSameScope(t *testing.T) {
	cases := []struct {
		target, skill string
		want          bool
	}{
		{"global", "global", true},
		{"global", "project:go-crawler", false},
		{"project:go-crawler", "global", false},
		{"project:go-crawler", "project:go-crawler", true},
		{"project:go-crawler", "project:other", false},
	}
	for _, testCase := range cases {
		if got := Covers(testCase.target, testCase.skill); got != testCase.want {
			t.Errorf("Covers(%q, %q) = %v, want %v", testCase.target, testCase.skill, got, testCase.want)
		}
	}
	if got := Covers("global", ""); !got {
		t.Error("an unset scope is global, not a project")
	}
}

// The id is a directory name under canonical/projects/, so a separator or a
// dot-dot segment in the config must be refused at validation time instead of
// choosing where files land.
func TestValidateRejectsAProjectIDThatIsNotAPathElement(t *testing.T) {
	for _, id := range []string{"../escape", "a/b", `a\b`, "..", "."} {
		cfg := Default(t.TempDir())
		cfg.Scopes.Projects = []ProjectScope{{ID: id, Root: t.TempDir(), Targets: []Target{{Type: "agents_md", Path: "./AGENTS.md", MaxTokens: 300}}}}
		if !hasProblem(cfg.Validate(), "scopes.projects[0].id") {
			t.Errorf("id %q must be refused as a directory name", id)
		}
	}
	cfg := Default(t.TempDir())
	cfg.Scopes.Projects = []ProjectScope{{ID: "go-crawler", Root: t.TempDir(), Targets: []Target{{Type: "agents_md", Path: "./AGENTS.md", MaxTokens: 300}}}}
	if HasErrors(cfg.Validate()) {
		t.Fatalf("a plain id must pass: %v", cfg.Validate())
	}
}

// A negative timeout reaches http.Client as an already-expired deadline, and an
// omitted one used to mean "wait forever". Validate must refuse the first and let
// the second fall back to DefaultTimeoutSec.
func TestValidateRejectsANegativeGatewayTimeout(t *testing.T) {
	cfg := Default(t.TempDir())
	gateway := cfg.Gateways["local_mlx"]
	gateway.TimeoutSec = -5
	cfg.Gateways["local_mlx"] = gateway

	problems := cfg.Validate()
	if !HasErrors(problems) || !hasProblem(problems, "gateways.local_mlx.timeout_sec") {
		t.Fatalf("a negative timeout must be a blocking problem: %v", problems)
	}
	for _, problem := range problems {
		if strings.HasPrefix(problem.Field, "gateways.local_mlx.timeout_sec") && !strings.Contains(problem.Detail, "0 uses the 120s default") {
			t.Fatalf("the problem must name the fallback: %+v", problem)
		}
	}

	zero := Default(t.TempDir())
	gateway = zero.Gateways["local_mlx"]
	gateway.TimeoutSec = 0
	zero.Gateways["local_mlx"] = gateway
	if hasProblem(zero.Validate(), "gateways.local_mlx.timeout_sec") {
		t.Fatalf("0 is the documented default, not an error: %v", zero.Validate())
	}
}

func TestValidateReasoningEffort(t *testing.T) {
	cfg := Default(t.TempDir())
	gw := cfg.Gateways["local_mlx"]
	gw.ReasoningEffort = "low"
	cfg.Gateways["local_mlx"] = gw
	if hasProblem(cfg.Validate(), "gateways.local_mlx.reasoning_effort") {
		t.Fatalf("valid reasoning_effort must pass: %v", cfg.Validate())
	}

	bad := Default(t.TempDir())
	gw = bad.Gateways["local_mlx"]
	gw.ReasoningEffort = "turbo"
	bad.Gateways["local_mlx"] = gw
	if !HasErrors(bad.Validate()) || !hasProblem(bad.Validate(), "gateways.local_mlx.reasoning_effort") {
		t.Fatalf("unknown reasoning_effort must be rejected: %v", bad.Validate())
	}
}

// The symlink policy decides whether the compiler writes through a link into
// another tool's tree, so a typo must fail the config instead of silently taking
// the cautious default.
func TestValidateRejectsAnUnknownSymlinkPolicy(t *testing.T) {
	cfg := Default(t.TempDir())
	cfg.Scopes.Global.Targets = []Target{{Type: "claude_code", Path: "~/.claude/skills", SymlinkPolicy: "copy-dettach"}}
	problems := cfg.Validate()
	found := false
	for _, problem := range problems {
		if problem.Severity == SeverityError && strings.Contains(problem.Field, "symlink_policy") {
			found = true
			if !strings.Contains(problem.Detail, "copy-dettach") {
				t.Fatalf("the problem must name the value: %q", problem.Detail)
			}
		}
	}
	if !found {
		t.Fatalf("a typo in symlink_policy was accepted: %+v", problems)
	}

	for _, policy := range []string{"", "skip_with_warning", "follow_canonical", "copy_detach"} {
		cfg := Default(t.TempDir())
		cfg.Scopes.Global.Targets = []Target{{Type: "claude_code", Path: "~/.claude/skills", SymlinkPolicy: policy}}
		if problems := cfg.Validate(); HasErrors(problems) {
			t.Fatalf("policy %q must be accepted: %+v", policy, problems)
		}
	}
}

func TestValidateWarnsAboutMissingPricingOnlyWhenTheCostBudgetIsEnabled(t *testing.T) {
	cfg := Default(t.TempDir())
	gateway := cfg.Gateways["remote_smart"]
	gateway.PricingPer1M = Pricing{}
	cfg.Gateways["remote_smart"] = gateway

	cfg.Routing.Budgets.MaxRemoteCostUSD = 0.5
	if !hasProblem(cfg.Validate(), "gateways.remote_smart.pricing_per_1m") {
		t.Fatalf("an enabled dollar budget must warn when pricing is missing: %v", cfg.Validate())
	}

	cfg.Routing.Budgets.MaxRemoteCostUSD = 0
	if hasProblem(cfg.Validate(), "gateways.remote_smart.pricing_per_1m") {
		t.Fatalf("token-only mode must not warn about dollar pricing: %v", cfg.Validate())
	}
}

func TestValidateAcceptsEmptyPrivacySpacesAsSingleSpaceMode(t *testing.T) {
	cfg := Default(t.TempDir())
	if hasProblem(cfg.Validate(), "routing.privacy_spaces") {
		t.Fatalf("an empty privacy space list is explicit single-space mode, not a warning: %v", cfg.Validate())
	}
}

// LoopbackURL is what decides whether a literal api_key is a warning or a
// failure, so its answer is a security decision. It had no test of its own —
// only the two callers exercised it incidentally — and `collider doctor` used to
// carry a second copy of exactly this logic.
func TestLoopbackURLCountsOnlyExactLoopbackHosts(t *testing.T) {
	loopback := []string{
		"http://localhost:11434/v1",
		"http://127.0.0.1:3425/v1",
		"http://[::1]:8080/v1",
		"https://something.localhost/v1",
	}
	for _, raw := range loopback {
		if !LoopbackURL(raw) {
			t.Fatalf("%s must count as loopback", raw)
		}
	}
	// A host that merely resolves to loopback, or a loopback address inside a
	// longer name, is not something a string check can prove: treating it as local
	// would let a literal key through on a gateway that may forward it.
	offMachine := []string{
		"https://api.example.com/v1",
		"http://10.0.0.5:8080/v1",
		"http://127.0.0.1.evil.example.com/v1",
		"not a url at all",
		"",
	}
	for _, raw := range offMachine {
		if LoopbackURL(raw) {
			t.Fatalf("%q must not count as loopback", raw)
		}
	}
}
