package cli

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/johnwangggg/memory-collider/internal/audit"
	"github.com/johnwangggg/memory-collider/internal/compile"
	"github.com/johnwangggg/memory-collider/internal/config"
	"github.com/johnwangggg/memory-collider/internal/outcome"
	"github.com/johnwangggg/memory-collider/internal/paths"
	"github.com/johnwangggg/memory-collider/internal/redact"
	"github.com/johnwangggg/memory-collider/internal/skill"
	"github.com/johnwangggg/memory-collider/internal/team"
	"github.com/johnwangggg/memory-collider/internal/watermark"
)

// `${KEY}` is an env reference, not a literal. The old length floor (len > 7)
// sent short names like ${SFH} into the literal branch and failed a config that
// is exactly what the tool asks for.
func TestCheckGatewaysTreatsBraceOnlyKeyAsEnvReference(t *testing.T) {
	t.Setenv("SFH", "")
	cfg := config.Default(t.TempDir())
	cfg.Gateways = map[string]config.Gateway{
		"remote": {Provider: "openai", BaseURL: "https://example.invalid/v1", APIKey: "${SFH}"},
	}

	checks := checkGateways(cfg)
	if len(checks) != 1 {
		t.Fatalf("checks = %d, want 1", len(checks))
	}
	if checks[0].status != "warn" {
		t.Fatalf("status = %q (%s), want warn: an unset env var is not a literal key", checks[0].status, checks[0].detail)
	}
	if !strings.Contains(checks[0].detail, "SFH") {
		t.Fatalf("detail = %q, want the env name", checks[0].detail)
	}
}

// os.Stat follows the link, so the symlink branch could never fire on a real
// link whose target was missing: it reported "missing" and hid the cause.
func TestCheckTargetsReportsSymlinkWithItsPath(t *testing.T) {
	home := setupHome(t)
	cfg, err := config.Load(paths.ConfigFile(home))
	if err != nil {
		t.Fatalf("load config: %v", err)
	}

	link := filepath.Join(home, "out", "claude", "skills")
	if err := os.MkdirAll(filepath.Dir(link), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	target := filepath.Join(home, "elsewhere")
	if err := os.Symlink(target, link); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	var found *checkResult
	for _, check := range checkTargets(cfg, home) {
		if strings.Contains(check.detail, "symlink") {
			c := check
			found = &c
			break
		}
	}
	if found == nil {
		t.Fatalf("a symlinked target was not diagnosed as a symlink: %+v", checkTargets(cfg, home))
	}
	if found.status != "warn" {
		t.Fatalf("status = %q, want warn", found.status)
	}
	if !strings.Contains(found.detail, link) || !strings.Contains(found.detail, target) {
		t.Fatalf("detail = %q, want both the link and its target", found.detail)
	}
}

// TestLoopbackGatewaysDoNotFailOnLiteralKeys is the dogfooding finding from the
// first real install: a key for a process on this machine cannot leak past it,
// and failing the config forces every ollama/magpie user to export a dummy
// secret for no reason.
func TestLoopbackGatewaysDoNotFailOnLiteralKeys(t *testing.T) {
	cfg := &config.Config{Gateways: map[string]config.Gateway{
		"magpie": {Provider: "openai_compatible", BaseURL: "http://127.0.0.1:3425/v1", APIKey: "local", IsLocal: false},
		"remote": {Provider: "openai_compatible", BaseURL: "https://api.example.com/v1", APIKey: "sk-literal", IsLocal: false},
	}}
	results := checkGateways(cfg)
	verdicts := map[string]checkResult{}
	for _, result := range results {
		verdicts[result.name] = result
	}
	// The loopback warning belongs to config.Validate(), under the precise field
	// name. checkGateways repeating it under the coarser gateway name made doctor
	// print the same fact twice and inflated the warn count it summarizes.
	if duplicate, exists := verdicts["gateways.magpie"]; exists {
		t.Fatalf("checkGateways must not re-report the loopback literal key: %+v", duplicate)
	}
	if verdicts["gateways.remote"].status != "fail" {
		t.Fatalf("a literal key off the machine is still a leak: %+v", verdicts["gateways.remote"])
	}
	warnings := 0
	for _, problem := range cfg.Validate() {
		if strings.Contains(problem.Detail, "literal key on a loopback gateway") {
			warnings++
			if problem.Field != "gateways.magpie.api_key" {
				t.Fatalf("the single warning must name the precise field, got %q", problem.Field)
			}
		}
	}
	if warnings != 1 {
		t.Fatalf("config validation must warn exactly once about the loopback key, got %d", warnings)
	}
}

// Dogfooding finding: `doctor` printed every loopback literal-key warning twice —
// once from config validation under the precise field name, once from its own
// gateway check under the coarser one — so the summary line counted one fact as
// two problems. The summary is what a user reads first.
func TestDoctorReportsEachProblemOnce(t *testing.T) {
	home := setupHome(t)
	cfg, err := config.Load(paths.ConfigFile(home))
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	cfg.Gateways["magpie"] = config.Gateway{
		Provider: "openai_compatible",
		BaseURL:  "http://127.0.0.1:3425/v1",
		Model:    "local-model",
		APIKey:   "local",
	}
	saved, err := cfg.Marshal()
	if err != nil {
		t.Fatalf("marshal config: %v", err)
	}
	if err := os.WriteFile(paths.ConfigFile(home), saved, 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	out, errOut, err := runCLI(t, "doctor")
	if err != nil {
		t.Fatalf("doctor must not fail on a warned-about loopback key: %v (%s)", err, errOut)
	}
	if count := strings.Count(out, "literal key on a loopback gateway"); count != 1 {
		t.Fatalf("the same warning appeared %d time(s):\n%s", count, out)
	}
}

// The catalog loaders drop an unparseable skill without a word, so a broken
// frontmatter reads as "no upstream skills" rather than "one skill is malformed".
// doctor is where a human is looking, so it names the file and the reason.
func TestDoctorNamesASkillTheLoaderWouldDrop(t *testing.T) {
	home := setupHome(t)
	dir := filepath.Join(home, "canonical", "global", "broken-skill")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	body := "---\nname: broken-skill\ndescription: d\nmetadata:\n  tier: 3\n---\n## Rules\n- x\n"
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(body), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}

	out, _, err := runCLI(t, "doctor")
	if err != nil {
		t.Fatalf("doctor must warn, not fail: %v", err)
	}
	if !strings.Contains(out, "broken-skill") || !strings.Contains(out, "metadata.tier") {
		t.Fatalf("doctor must name the skill and the reason it would be dropped:\n%s", out)
	}
}

// A failing doctor still owes its consumer a document: the day something is
// broken is exactly the day a script must not receive prose.
func TestDoctorJSONEmitsTheDocumentEvenWhenACheckFails(t *testing.T) {
	home := setupHome(t)
	cfg, err := config.Load(paths.ConfigFile(home))
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	// A literal key on a gateway that is not on this machine is a FAIL, not a warn.
	cfg.Gateways["remote"] = config.Gateway{
		Provider: "openai_compatible",
		BaseURL:  "https://api.example.com/v1",
		Model:    "m",
		APIKey:   "sk-literal",
	}
	saved, err := cfg.Marshal()
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if err := os.WriteFile(paths.ConfigFile(home), saved, 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}

	out, _, runErr := runCLI(t, "doctor", "--json")
	var coded *exitError
	if !errors.As(runErr, &coded) || coded.code != 2 {
		t.Fatalf("a failing check must exit 2, got %v", runErr)
	}
	var document struct {
		Home   string `json:"home"`
		Checks []struct {
			Name   string `json:"name"`
			Status string `json:"status"`
			Detail string `json:"detail"`
		} `json:"checks"`
		Summary struct {
			OK   int `json:"ok"`
			Warn int `json:"warn"`
			Fail int `json:"fail"`
		} `json:"summary"`
	}
	if err := json.Unmarshal([]byte(out), &document); err != nil {
		t.Fatalf("stdout is not one JSON document: %v\n%s", err, out)
	}
	if document.Home != home {
		t.Fatalf("document must name the home it diagnosed: %q vs %q", document.Home, home)
	}
	if document.Summary.Fail == 0 {
		t.Fatalf("summary must count the failure: %+v", document.Summary)
	}
	counted := 0
	for _, check := range document.Checks {
		if check.Status == "fail" {
			counted++
		}
	}
	if counted != document.Summary.Fail {
		t.Fatalf("summary (%d) disagrees with the rows (%d)", document.Summary.Fail, counted)
	}
	found := false
	for _, check := range document.Checks {
		if check.Status == "fail" && strings.Contains(check.Name, "api_key") {
			found = true
		}
	}
	if !found {
		t.Fatalf("the failing check must be named in the document: %+v", document.Checks)
	}
}

// doctor reported a healthy install on a machine where nothing could run: it never
// loaded redaction.yaml or bindings.yaml, so an invalid regex (which stops every
// masking command — a dictionary that cannot be compiled is not a reason to mask
// less) and a corrupt bindings table (which stops adopt) both showed as "0 fail".
func TestDoctorLoadsTheFilesEveryCommandDependsOn(t *testing.T) {
	home := setupHome(t)

	if err := os.WriteFile(filepath.Join(home, "redaction.yaml"), []byte("custom_regexes:\n  - name: broken\n    pattern: \"[unclosed\"\n"), 0o600); err != nil {
		t.Fatalf("write redaction: %v", err)
	}
	// The cause, asserted directly: the loader the pipeline uses really does fail on
	// this file, so doctor reporting ok would be the lie.
	if _, err := redact.LoadSpaces(filepath.Join(home, "redaction.yaml")); err == nil {
		t.Fatal("the fixture must actually break redact.LoadSpaces")
	}
	cfg, err := config.Load(paths.ConfigFile(home))
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	cfg.Redaction.CustomRulesFile = filepath.Join(home, "redaction.yaml")
	if got := checkRedaction(cfg); got.status != "fail" {
		t.Fatalf("an invalid dictionary must be a fail, got %+v", got)
	}
	cfg.Redaction.CustomRulesFile = ""
	if got := checkRedaction(cfg); got.status != "ok" {
		t.Fatalf("no configured dictionary is the default, not a problem: %+v", got)
	}

	if err := os.WriteFile(filepath.Join(home, "bindings.yaml"), []byte("bindings: [oops\n"), 0o600); err != nil {
		t.Fatalf("write bindings: %v", err)
	}
	if got := checkBindings(home); got.status != "fail" || !strings.Contains(got.detail, "bindings.yaml") {
		t.Fatalf("a corrupt bindings table must be a fail naming the file, got %+v", got)
	}

	out, _, runErr := runCLI(t, "doctor")
	var coded *exitError
	if !errors.As(runErr, &coded) || coded.code != 2 {
		t.Fatalf("a broken install must exit 2, got %v", runErr)
	}
	if !strings.Contains(out, "bindings") || !strings.Contains(out, "redaction") {
		t.Fatalf("doctor must name both broken files:\n%s", out)
	}
}

// The fourth gap of this shape: a state file grew a reader and the diagnosis did not
// follow. outcome exits 2 on a bad outcomes.jsonl and trial status exits 1 on a bad
// verdict ledger, while doctor reported 0 fail on the same home.
func TestDoctorParsesEveryLedgerACommandReads(t *testing.T) {
	home := setupHome(t)
	if out, _, err := runCLI(t, "doctor"); err != nil {
		t.Fatalf("a fresh home must be clean: %v\n%s", err, out)
	}

	// Each fixture is the corruption a real run produces: a truncated append.
	for path, content := range map[string]string{
		"outcomes.jsonl":       "not json\n",
		"audit_verdicts.jsonl": "{\"broken\n",
		"watermarks.json":      "{\"consumed\": [",
	} {
		if err := os.WriteFile(filepath.Join(home, "state", path), []byte(content), 0o600); err != nil {
			t.Fatalf("write %s: %v", path, err)
		}
	}

	// The cause, asserted directly: the loaders the commands use really do fail, so a
	// clean doctor summary would be the lie.
	if _, err := outcome.Load(home); err == nil {
		t.Fatal("the fixture must actually break outcome.Load")
	}
	if _, err := audit.LoadLedger(home); err == nil {
		t.Fatal("the fixture must actually break audit.LoadLedger")
	}
	if _, err := watermark.Load(home); err == nil {
		t.Fatal("the fixture must actually break watermark.Load")
	}

	results := checkStateFiles(home)
	named := map[string]bool{}
	for _, result := range results {
		if result.status != "fail" {
			t.Fatalf("every broken store is a fail, got %+v", result)
		}
		named[result.name] = true
	}
	for _, want := range []string{"state:outcomes", "state:audit-verdicts", "state:watermarks"} {
		if !named[want] {
			t.Fatalf("%s was not reported: %+v", want, results)
		}
	}

	out, _, runErr := runCLI(t, "doctor")
	var coded *exitError
	if !errors.As(runErr, &coded) || coded.code != 2 {
		t.Fatalf("doctor must exit 2 on a home where commands fail, got %v", runErr)
	}
	if strings.Contains(out, "0 fail") {
		t.Fatalf("doctor must not summarize a broken install as clean:\n%s", out)
	}
}

// "No manifest yet" and "the manifest is unreadable" used to share one line, and the
// shared line said the friendlier of the two — so a corrupt pinned manifest, which is
// the state an enforced team cannot start from, read as "just run team pull".
func TestDoctorSeparatesAMissingTeamManifestFromACorruptOne(t *testing.T) {
	home := setupHome(t)
	cfg, err := config.Load(paths.ConfigFile(home))
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	cfg.Team = &config.Team{Repository: "https://example.invalid/org.git"}
	saved, err := cfg.Marshal()
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if err := os.WriteFile(paths.ConfigFile(home), saved, 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}

	absent := checkTeamManifest(cfg, home)
	if len(absent) != 1 || absent[0].status != "warn" {
		t.Fatalf("an absent manifest is a warn: %+v", absent)
	}

	statePath := team.StatePath(home)
	if err := os.MkdirAll(filepath.Dir(statePath), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(statePath, []byte("version: [oops\n"), 0o600); err != nil {
		t.Fatalf("write state: %v", err)
	}
	corrupt := checkTeamManifest(cfg, home)
	if len(corrupt) != 1 || corrupt[0].status != "fail" {
		t.Fatalf("a corrupt manifest is a fail, got %+v", corrupt)
	}
	if !strings.Contains(corrupt[0].detail, "state") && !strings.Contains(corrupt[0].detail, "yaml") {
		t.Fatalf("the failure must name what could not be read: %+v", corrupt[0])
	}
}

// doctor checked the target DIRECTORY and reported ok, while the compile it is
// diagnosing skips a per-skill symlink inside that directory. The link case could
// never fire for the thing that actually stops a write.
func TestDoctorSeesASymlinkedSkillNotJustASymlinkedDirectory(t *testing.T) {
	home := setupHome(t)
	cfg, err := config.Load(paths.ConfigFile(home))
	if err != nil {
		t.Fatalf("load config: %v", err)
	}

	// A skill that exists only in canonical/, and a target directory holding a
	// symlink where that skill would be written.
	writeSkill(t, filepath.Join(home, "canonical", "global"), "systematic-debugging")
	external := filepath.Join(home, "external-pkg")
	if err := os.MkdirAll(external, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	var claude config.ResolvedTarget
	for _, target := range activeTargets(cfg) {
		if target.Type == "claude_code" {
			claude = target
		}
	}
	linkDir := filepath.Join(claude.Resolved().Path, "systematic-debugging")
	if err := os.MkdirAll(filepath.Dir(linkDir), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.Symlink(external, linkDir); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	// The cause: the compile really does skip this file, so a doctor row that says
	// the target is fine is describing the wrong question.
	entry := skill.Skill{Name: "systematic-debugging", Scope: "global", Description: "Debug by evidence"}
	plans, err := compile.Plan(entry, claude)
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	if len(plans) == 0 || plans[0].Action != compile.ActionSkip {
		t.Fatalf("the fixture must actually make the compile skip: %+v", plans)
	}

	var sawSymlink bool
	for _, result := range checkTargets(cfg, home) {
		if strings.Contains(result.detail, "symlink") {
			sawSymlink = true
		}
	}
	if !sawSymlink {
		t.Fatalf("doctor reported the target as usable while a compile skips its per-skill link: %+v", checkTargets(cfg, home))
	}
}

// With enforcement on, a drifted upstream list is not a warning: sync, collide and
// everything else that reads the upstream set refuse to run. Reporting it as a warn let
// `doctor` exit 0 on an install that was entirely blocked — the diagnosis saying "fine,
// mostly" about the one state it exists to explain.
func TestDoctorFailsTheTeamRowWhenEnforcementBlocksTheInstall(t *testing.T) {
	home := setupHome(t)
	repo := teamRepo(t, `version: "1"
upstreams:
  - name: demo-skills
    type: git
    url: https://example.invalid/demo.git
    ref: main
`)
	if _, _, err := runCLI(t, "--home", home, "team", "pull", "--repo", repo); err != nil {
		t.Fatalf("team pull: %v", err)
	}

	// The pulled state is clean.
	out, _, _ := runCLI(t, "--home", home, "doctor")
	teamLine := findCheckLine(out, "team")
	if !strings.Contains(teamLine, " OK ") || !strings.Contains(teamLine, "no drift") {
		t.Fatalf("a clean team must be OK, got %q", teamLine)
	}

	// Add an upstream the manifest does not have: enforcement now blocks the install.
	path := filepath.Join(home, "config.yaml")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	if err := os.WriteFile(path, []byte(strings.Replace(string(raw), "  - name: demo-skills",
		"  - name: rogue-upstream\n    type: git\n    url: https://example.invalid/rogue.git\n    ref: main\n  - name: demo-skills", 1)), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	// The cause first: the install really is blocked.
	if _, _, err := runCLI(t, "--home", home, "sync"); err == nil {
		t.Fatalf("the fixture must block sync; it did not")
	}

	out, _, _ = runCLI(t, "--home", home, "doctor")
	teamLine = findCheckLine(out, "team")
	if !strings.Contains(teamLine, " FAIL ") {
		t.Fatalf("a drifted enforced team must be a fail, got %q", teamLine)
	}
	if !strings.Contains(teamLine, "collider team pull") {
		t.Fatalf("the row must carry the fix, got %q", teamLine)
	}
}

// Enforcement off leaves the same drift a warning: nothing is blocked.
func TestDoctorOnlyWarnsTheTeamRowWhenEnforcementIsOff(t *testing.T) {
	home := setupHome(t)
	repo := teamRepo(t, `version: "1"
upstreams:
  - name: demo-skills
    type: git
    url: https://example.invalid/demo.git
    ref: main
`)
	if _, _, err := runCLI(t, "--home", home, "team", "pull", "--repo", repo); err != nil {
		t.Fatalf("team pull: %v", err)
	}
	path := filepath.Join(home, "config.yaml")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	edited := strings.Replace(string(raw), "enforce: true", "enforce: false", 1)
	edited = strings.Replace(edited, "  - name: demo-skills",
		"  - name: rogue-upstream\n    type: git\n    url: https://example.invalid/rogue.git\n    ref: main\n  - name: demo-skills", 1)
	if err := os.WriteFile(path, []byte(edited), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	// Nothing is blocked now: sync may fail for its own reasons (no network, an
	// unreachable upstream), but it must not fail with the enforcement message. The
	// severity claim only needs that distinction, not a working network.
	if _, errOut, err := runCLI(t, "--home", home, "sync"); err != nil &&
		strings.Contains(errOut+err.Error(), "team enforcement") {
		t.Fatalf("enforcement off must not block sync: %v\n%s", err, errOut)
	}
	out, _, _ := runCLI(t, "--home", home, "doctor")
	teamLine := findCheckLine(out, "team")
	if !strings.Contains(teamLine, " WARN ") {
		t.Fatalf("unenforced drift must stay a warn, got %q", teamLine)
	}
}

// findCheckLine returns the doctor row for one check name.
func findCheckLine(out, name string) string {
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, " "+name+" ") {
			return line
		}
	}
	return ""
}
