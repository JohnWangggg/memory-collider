package redact

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeDictionary lays out an L2 file the way `collider init` does, so the test reads
// the same shape a user edits.
func writeDictionary(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "redaction.yaml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("write dictionary: %v", err)
	}
	return path
}

const layeredDictionary = `
custom_terms:
  AcmeCore: <PROJECT_A>
spaces:
  work:
    custom_terms:
      AcmePayCore: <EMPLOYEE_ID>
    custom_regexes:
      - name: ticket
        pattern: 'TICKET-\d{4}'
        replacement: <TICKET>
  personal:
    custom_terms:
      HomeLab: <HOME_LAB>
`

// TestPerSpaceTermsDoNotLeakAcrossSpaces is the whole reason the dictionary is
// scoped: a codename registered for one Space must not be masked (and counted)
// on another Space's transcript, and must not mask nothing on its own.
func TestPerSpaceTermsDoNotLeakAcrossSpaces(t *testing.T) {
	spaces, err := LoadSpaces(writeDictionary(t, layeredDictionary))
	if err != nil {
		t.Fatalf("LoadSpaces: %v", err)
	}

	work, stats := spaces.For("work").Redact("AcmePayCore deploys via AcmeCore, ticket TICKET-1234")
	if strings.Contains(work, "AcmePayCore") || strings.Contains(work, "AcmeCore") || strings.Contains(work, "TICKET-1234") {
		t.Fatalf("work text still carries a codename: %q", work)
	}
	if !strings.Contains(work, "<EMPLOYEE_ID>") || !strings.Contains(work, "<PROJECT_A>") || !strings.Contains(work, "<TICKET>") {
		t.Fatalf("work text missing a placeholder: %q", work)
	}
	if stats.CustomTerm != 3 {
		t.Fatalf("work custom_terms_masked = %d, want 3", stats.CustomTerm)
	}

	personal, stats := spaces.For("personal").Redact("AcmePayCore and HomeLab")
	if strings.Contains(personal, "HomeLab") {
		t.Fatalf("personal text still carries its own codename: %q", personal)
	}
	// AcmePayCore belongs to `work`; masking it here would mean the dictionaries
	// were never separated.
	if !strings.Contains(personal, "AcmePayCore") {
		t.Fatalf("personal text masked a term registered for another space: %q", personal)
	}
	if stats.CustomTerm != 1 {
		t.Fatalf("personal custom_terms_masked = %d, want 1", stats.CustomTerm)
	}

	// The global dictionary still applies everywhere, beside the space's own.
	global, _ := spaces.For("unregistered").Redact("AcmeCore")
	if global != "<PROJECT_A>" {
		t.Fatalf("unregistered space did not get the global dictionary: %q", global)
	}
}

// TestSpaceEngineKeepsTheGlobalTerms: a space dictionary extends the global one.
// Replacing it would silently unmask whatever the user wrote at the top level.
func TestSpaceEngineKeepsTheGlobalTerms(t *testing.T) {
	spaces, err := LoadSpaces(writeDictionary(t, layeredDictionary))
	if err != nil {
		t.Fatalf("LoadSpaces: %v", err)
	}
	out, _ := spaces.For("work").Redact("AcmeCore then AcmePayCore")
	if out != "<PROJECT_A> then <EMPLOYEE_ID>" {
		t.Fatalf("work engine dropped the global terms: %q", out)
	}
}

// TestSpaceWinsOnASharedTerm: the narrower dictionary is the one the user just
// wrote for this Space, so it takes precedence.
func TestSpaceWinsOnASharedTerm(t *testing.T) {
	spaces, err := LoadSpaces(writeDictionary(t, `
custom_terms:
  Acme: <PROJECT>
spaces:
  work:
    custom_terms:
      Acme: <PROJECT_WORK>
`))
	if err != nil {
		t.Fatalf("LoadSpaces: %v", err)
	}
	if got, _ := spaces.For("work").Redact("Acme"); got != "<PROJECT_WORK>" {
		t.Fatalf("work engine used %q, want the space's own placeholder", got)
	}
	if got, _ := spaces.For("personal").Redact("Acme"); got != "<PROJECT>" {
		t.Fatalf("personal engine used %q, want the global placeholder", got)
	}
}

// TestMissingDictionaryStillMasksL1: L2 is optional, L1 never is. An empty setting
// is the only "not configured"; a named file that is not there is an error, which
// redact_test.go covers.
func TestMissingDictionaryStillMasksL1(t *testing.T) {
	spaces, err := LoadSpaces("")
	if err != nil {
		t.Fatalf("LoadSpaces with no dictionary: %v", err)
	}
	if spaces.Global() == nil {
		t.Fatal("missing dictionary produced a nil global engine")
	}
	out, stats := spaces.For("anything").Redact("token sk-ant-abcdefghijklmnopqrstuvwx")
	if strings.Contains(out, "sk-ant-") || stats.Secrets == 0 {
		t.Fatalf("L1 did not run: %q %+v", out, stats)
	}
}

// TestSpaceIDsAreSortedAndComplete lets `collider doctor` print the configured spaces
// in a stable order.
func TestSpaceIDsAreSortedAndComplete(t *testing.T) {
	spaces, err := LoadSpaces(writeDictionary(t, layeredDictionary))
	if err != nil {
		t.Fatalf("LoadSpaces: %v", err)
	}
	got := spaces.SpaceIDs()
	if len(got) != 2 || got[0] != "personal" || got[1] != "work" {
		t.Fatalf("SpaceIDs = %v, want [personal work]", got)
	}
	if len(spaces.Regexes()) != 1 || spaces.Regexes()[0].Name != "ticket" {
		t.Fatalf("Regexes = %+v, want the one space regex", spaces.Regexes())
	}
}

// TestBrokenSpaceRegexFailsTheLoad: a dictionary that cannot compile must stop
// the run, not silently mask less.
func TestBrokenSpaceRegexFailsTheLoad(t *testing.T) {
	_, err := LoadSpaces(writeDictionary(t, `
spaces:
  work:
    custom_regexes:
      - name: broken
        pattern: '('
        replacement: x
`))
	if err == nil {
		t.Fatal("a broken space regex compiled; the engine is silently weaker")
	}
	if !strings.Contains(err.Error(), "spaces.work") {
		t.Fatalf("error does not name the space: %v", err)
	}
}

// TestNilSpacesIsNotAPanic: callers may hold a nil *Spaces (an older config path),
// and the contract is "nil means L1 only", not a crash.
func TestNilSpacesIsNotAPanic(t *testing.T) {
	var spaces *Spaces
	if spaces.For("work") != nil || spaces.Global() != nil || spaces.SpaceIDs() != nil {
		t.Fatal("nil *Spaces must resolve to nil engines")
	}
}
