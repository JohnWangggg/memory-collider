package ledger

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/johnwangggg/memory-collider/internal/testutil"
)

func tempHome(t *testing.T) string {
	t.Helper()
	return t.TempDir()
}

func global(skill, collisionType string) Identity {
	return For(skill, collisionType, "")
}

func TestIgnoreSuppressesUntilLifted(t *testing.T) {
	home := tempHome(t)
	store, err := Load(home)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if store.Len() != 0 {
		t.Fatalf("a missing ledger must be empty, got %d", store.Len())
	}
	if err := store.Ignore(global("my-debug", "missing_guardrail"), "the rule is already in CLAUDE.md", "", "", ""); err != nil {
		t.Fatalf("Ignore: %v", err)
	}
	now := time.Now().UTC()
	suppressed, reason := store.Suppressed(global("my-debug", "missing_guardrail"), "", now, DefaultCooldown)
	if !suppressed {
		t.Fatal("an ignored collision must be suppressed")
	}
	if reason != "ignored globally: the rule is already in CLAUDE.md" {
		t.Fatalf("reason = %q", reason)
	}
	// Skill and type are matched case-insensitively; another type is untouched.
	if suppressed, _ := store.Suppressed(global("My-Debug", "MISSING_GUARDRAIL"), "", now, DefaultCooldown); !suppressed {
		t.Fatal("key matching must be case-insensitive")
	}
	if suppressed, _ := store.Suppressed(global("my-debug", "trigger_mismatch"), "", now, DefaultCooldown); suppressed {
		t.Fatal("a different collision type must not be suppressed")
	}

	if err := store.Lift(global("my-debug", "missing_guardrail")); err != nil {
		t.Fatalf("Lift: %v", err)
	}
	if suppressed, _ := store.Suppressed(global("my-debug", "missing_guardrail"), "", now, DefaultCooldown); suppressed {
		t.Fatal("lifting must un-suppress the identity")
	}

	// The file mode matters: decisions can name internal rules.
	info, err := os.Stat(FilePath(home))
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	testutil.ExpectMode(t, info, 0o600)
}

func TestSkipIsACooldownNotAMute(t *testing.T) {
	store, _ := Load(tempHome(t))
	if err := store.Append(Entry{Skill: "s", CollisionType: "missing_guardrail", Action: ActionSkipped, At: "2026-01-01T00:00:00Z", Reason: "not this week"}); err != nil {
		t.Fatalf("Append: %v", err)
	}
	during := time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC)
	suppressed, reason := store.Suppressed(global("s", "missing_guardrail"), "", during, DefaultCooldown)
	if !suppressed {
		t.Fatal("a recent skip must hold the proposal back")
	}
	if reason != "skipped 4d ago: not this week" {
		t.Fatalf("reason = %q", reason)
	}
	after := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	if suppressed, _ := store.Suppressed(global("s", "missing_guardrail"), "", after, DefaultCooldown); suppressed {
		t.Fatal("a skip must expire; otherwise it is an ignore with a misleading name")
	}
}

func TestUnparsableTimestampDoesNotMuteForever(t *testing.T) {
	store, _ := Load(tempHome(t))
	if err := store.Append(Entry{Skill: "s", CollisionType: "x", Action: ActionSkipped, At: "not-a-time"}); err != nil {
		t.Fatalf("Append: %v", err)
	}
	if suppressed, _ := store.Suppressed(global("s", "x"), "", time.Now().UTC(), DefaultCooldown); suppressed {
		t.Fatal("an unreadable timestamp must fail open, not mute the identity forever")
	}
}

func TestLoadRejectsCorruptLineAndKeepsFileUntouched(t *testing.T) {
	home := tempHome(t)
	if err := os.MkdirAll(filepath.Join(home, "state"), 0o700); err != nil {
		t.Fatal(err)
	}
	raw := `{"skill":"a","collision_type":"b","action":"ignored"}` + "\n" + `{not json` + "\n"
	if err := os.WriteFile(FilePath(home), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(home); err == nil {
		t.Fatal("a corrupt ledger must be reported, not silently reset")
	}
}

func TestAppendRejectsIncompleteOrUnknownDecisions(t *testing.T) {
	store, _ := Load(tempHome(t))
	cases := []struct {
		name  string
		entry Entry
	}{
		{"no skill", Entry{CollisionType: "x", Action: ActionIgnored}},
		{"unknown action", Entry{Skill: "s", CollisionType: "x", Action: "maybe"}},
		{"unknown scope", Entry{Skill: "s", CollisionType: "x", Action: ActionIgnored, Scope: "galaxy"}},
		{"project scope without project", Entry{Skill: "s", CollisionType: "x", Action: ActionIgnored, Scope: ScopeProject}},
		{"unknown expiry", Entry{Skill: "s", CollisionType: "x", Action: ActionIgnored, Until: "next tuesday"}},
	}
	for _, tc := range cases {
		if err := store.Append(tc.entry); err == nil {
			t.Fatalf("%s must be rejected", tc.name)
		}
	}
}

func TestStandingShowsTheDecisionInForce(t *testing.T) {
	store, _ := Load(tempHome(t))
	_ = store.Ignore(global("alpha", "missing_guardrail"), "old", "", "", "")
	_ = store.Lift(global("alpha", "missing_guardrail"))
	_ = store.Ignore(global("beta", "trigger_mismatch"), "no", "", "", "")

	rows := store.Standing()
	if len(rows) != 2 {
		t.Fatalf("rows = %d, want 2 (one per identity)", len(rows))
	}
	if rows[0].Skill != "alpha" || rows[0].Action != ActionAccepted {
		t.Fatalf("first row = %+v, want alpha accepted (the newest decision)", rows[0])
	}
	if rows[1].Skill != "beta" || rows[1].Action != ActionIgnored {
		t.Fatalf("second row = %+v", rows[1])
	}
	now := time.Now().UTC()
	if store.InForce(rows[0], "", now, DefaultCooldown) {
		t.Fatal("a lifted identity must not be in force")
	}
	if !store.InForce(rows[1], "", now, DefaultCooldown) {
		t.Fatal("an ignored identity must be in force")
	}
}

// A project-scoped ignore mutes one repository and leaves every other one alone.
// This is the whole reason the scope exists: a rule that is wrong in one repo is
// often exactly right in the next one.
func TestProjectScopeMutesOneProjectOnly(t *testing.T) {
	store, _ := Load(tempHome(t))
	here := For("deploy", "trigger_mismatch", "/work/alpha")
	there := For("deploy", "trigger_mismatch", "/work/beta")
	if err := store.Ignore(here, "alpha deploys differently", "", "", ""); err != nil {
		t.Fatalf("Ignore: %v", err)
	}
	now := time.Now().UTC()
	suppressed, reason := store.Suppressed(here, "", now, DefaultCooldown)
	if !suppressed {
		t.Fatal("a project-scoped ignore must mute its own project")
	}
	if reason != "ignored in /work/alpha: alpha deploys differently" {
		t.Fatalf("reason = %q", reason)
	}
	if suppressed, _ := store.Suppressed(there, "", now, DefaultCooldown); suppressed {
		t.Fatal("a project-scoped ignore must not mute another project")
	}
	// A collision that arrived without a project cannot be covered by a project
	// decision: there is no way to prove it is the same one.
	if suppressed, _ := store.Suppressed(global("deploy", "trigger_mismatch"), "", now, DefaultCooldown); suppressed {
		t.Fatal("a project decision must not cover an unattributed collision")
	}
}

// A global ignore outranks a project one, and a project accept lifts only its own
// project.
func TestGlobalIgnoreCoversEveryProjectAndProjectLiftIsLocal(t *testing.T) {
	store, _ := Load(tempHome(t))
	if err := store.Ignore(global("deploy", "local_conflict"), "never", "", "", ""); err != nil {
		t.Fatalf("Ignore: %v", err)
	}
	now := time.Now().UTC()
	for _, project := range []string{"", "/work/alpha", "/work/beta"} {
		if suppressed, _ := store.Suppressed(For("deploy", "local_conflict", project), "", now, DefaultCooldown); !suppressed {
			t.Fatalf("a global ignore must cover project %q", project)
		}
	}
	if err := store.Lift(For("deploy", "local_conflict", "/work/alpha")); err != nil {
		t.Fatalf("Lift: %v", err)
	}
	if suppressed, _ := store.Suppressed(For("deploy", "local_conflict", "/work/alpha"), "", now, DefaultCooldown); suppressed {
		t.Fatal("a project accept must lift the global ignore for its own project")
	}
	if suppressed, _ := store.Suppressed(For("deploy", "local_conflict", "/work/beta"), "", now, DefaultCooldown); !suppressed {
		t.Fatal("a project accept must not lift the ignore for a different project")
	}
}

// "Until the upstream changes" must survive a sync that did not touch the skill and
// re-open as soon as one did.
func TestUpstreamExpiryReopensWhenTheBaseMoves(t *testing.T) {
	store, _ := Load(tempHome(t))
	anchor := "aaaa"
	if err := store.Ignore(global("s", "upstream_upgrade"), "seen it", "", UntilUpstreamChange, anchor); err != nil {
		t.Fatalf("Ignore: %v", err)
	}
	now := time.Now().UTC()
	suppressed, reason := store.Suppressed(global("s", "upstream_upgrade"), anchor, now, DefaultCooldown)
	if !suppressed {
		t.Fatal("an upstream-expiring ignore must hold while the base is unchanged")
	}
	if reason != "ignored globally until the upstream changes: seen it" {
		t.Fatalf("reason = %q", reason)
	}
	if suppressed, _ := store.Suppressed(global("s", "upstream_upgrade"), "bbbb", now, DefaultCooldown); suppressed {
		t.Fatal("a changed upstream base must re-open the decision")
	}
	if suppressed, _ := store.Suppressed(global("s", "upstream_upgrade"), "", now, DefaultCooldown); suppressed {
		t.Fatal("an unknown upstream fingerprint must fail open, not mute forever")
	}
}

// Recording an expiry with nothing to compare against would either mute forever or
// re-open immediately. Refusing is the only honest answer.
func TestUpstreamExpiryNeedsAFingerprint(t *testing.T) {
	store, _ := Load(tempHome(t))
	if err := store.Ignore(global("s", "upstream_upgrade"), "", "", UntilUpstreamChange, ""); err == nil {
		t.Fatal("an upstream expiry without a fingerprint must be refused")
	}
}

// Standing separates a project decision from a global one for the same skill, so
// `collider ignore --list` shows both instead of collapsing them into one row.
func TestStandingKeepsGlobalAndProjectDecisionsApart(t *testing.T) {
	store, _ := Load(tempHome(t))
	_ = store.Ignore(global("deploy", "trigger_mismatch"), "everywhere", "", "", "")
	_ = store.Ignore(For("deploy", "trigger_mismatch", "/work/alpha"), "here too", "", "", "")
	rows := store.Standing()
	if len(rows) != 2 {
		t.Fatalf("rows = %d, want 2 (global and project are different identities)", len(rows))
	}
	if rows[0].Scope == ScopeProject {
		t.Fatalf("global row must sort first, got %+v", rows[0])
	}
	if rows[1].Scope != ScopeProject || rows[1].Project != "/work/alpha" {
		t.Fatalf("project row = %+v", rows[1])
	}
}

// A ledger written before scopes existed has no scope field; every decision in it
// was global, and it must keep working unchanged.
func TestLegacyEntriesWithoutScopeKeepSuppressing(t *testing.T) {
	home := tempHome(t)
	if err := os.MkdirAll(filepath.Join(home, "state"), 0o700); err != nil {
		t.Fatal(err)
	}
	raw := `{"at":"2026-01-01T00:00:00Z","skill":"s","collision_type":"missing_guardrail","action":"ignored","reason":"old style"}` + "\n"
	if err := os.WriteFile(FilePath(home), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	store, err := Load(home)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	now := time.Now().UTC()
	if suppressed, _ := store.Suppressed(For("s", "missing_guardrail", "/work/alpha"), "", now, DefaultCooldown); !suppressed {
		t.Fatal("a pre-scope entry must behave as a global decision")
	}
}

// A cooldown that ran out says nothing about the decisions recorded before it.
// Treating the expiry as the final answer silently unmuted an older permanent
// ignore the reviewer never lifted.
func TestExpiredSkipDoesNotUnmuteAnEarlierPermanentIgnore(t *testing.T) {
	store, _ := Load(tempHome(t))
	if err := store.Append(Entry{At: "2026-01-01T00:00:00Z", Skill: "s", CollisionType: "missing_guardrail", Action: ActionIgnored, Reason: "never wanted here"}); err != nil {
		t.Fatalf("Append ignore: %v", err)
	}
	if err := store.Append(Entry{At: "2026-02-01T00:00:00Z", Skill: "s", CollisionType: "missing_guardrail", Action: ActionSkipped, Reason: "later"}); err != nil {
		t.Fatalf("Append skip: %v", err)
	}
	now := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC) // the skip is long expired
	suppressed, reason := store.Suppressed(global("s", "missing_guardrail"), "", now, DefaultCooldown)
	if !suppressed {
		t.Fatal("an expired skip must not unmute the permanent ignore recorded before it")
	}
	if !strings.Contains(reason, "never wanted here") {
		t.Fatalf("reason = %q, want the older permanent ignore", reason)
	}
}

// An ignore whose upstream moved re-opens that decision; it does not erase the
// permanent decision behind it either.
func TestUpstreamExpiredIgnoreDoesNotUnmuteAnEarlierPermanentIgnore(t *testing.T) {
	store, _ := Load(tempHome(t))
	if err := store.Append(Entry{At: "2026-01-01T00:00:00Z", Skill: "s", CollisionType: "upstream_upgrade", Action: ActionIgnored, Reason: "settled"}); err != nil {
		t.Fatalf("Append ignore: %v", err)
	}
	if err := store.Append(Entry{At: "2026-02-01T00:00:00Z", Skill: "s", CollisionType: "upstream_upgrade", Action: ActionIgnored, Until: UntilUpstreamChange, UpstreamHash: "aaaa", Reason: "seen it"}); err != nil {
		t.Fatalf("Append upstream ignore: %v", err)
	}
	now := time.Now().UTC()
	suppressed, reason := store.Suppressed(global("s", "upstream_upgrade"), "bbbb", now, DefaultCooldown)
	if !suppressed {
		t.Fatal("an expired upstream ignore must fall back to the permanent ignore behind it")
	}
	if !strings.Contains(reason, "settled") {
		t.Fatalf("reason = %q, want the older permanent ignore", reason)
	}
}

// InForce asks the ledger about the upstream as it is now. Comparing the row with
// its own recorded hash always matched, so the decision never expired.
func TestInForceComparesAgainstTheCurrentUpstreamHash(t *testing.T) {
	store, _ := Load(tempHome(t))
	if err := store.Ignore(global("s", "upstream_upgrade"), "seen it", "", UntilUpstreamChange, "aaaa"); err != nil {
		t.Fatalf("Ignore: %v", err)
	}
	rows := store.Standing()
	if len(rows) != 1 {
		t.Fatalf("rows = %d, want 1", len(rows))
	}
	now := time.Now().UTC()
	if !store.InForce(rows[0], "aaaa", now, DefaultCooldown) {
		t.Fatal("an unchanged upstream must leave the decision in force")
	}
	if store.InForce(rows[0], "bbbb", now, DefaultCooldown) {
		t.Fatal("a moved upstream must take the decision out of force")
	}
	if store.InForce(rows[0], "", now, DefaultCooldown) {
		t.Fatal("an unprovable upstream must fail open")
	}
}
