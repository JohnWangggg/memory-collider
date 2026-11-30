package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/johnwangggg/memory-collider/internal/config"
	"github.com/johnwangggg/memory-collider/internal/paths"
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
	for _, check := range checkTargets(cfg) {
		if strings.Contains(check.detail, "symlink") {
			c := check
			found = &c
			break
		}
	}
	if found == nil {
		t.Fatalf("a symlinked target was not diagnosed as a symlink: %+v", checkTargets(cfg))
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
	if verdicts["gateways.magpie"].status != "warn" {
		t.Fatalf("loopback literal key must degrade to warn, got %+v", verdicts["gateways.magpie"])
	}
	if verdicts["gateways.remote"].status != "fail" {
		t.Fatalf("a literal key off the machine is still a leak: %+v", verdicts["gateways.remote"])
	}
}
