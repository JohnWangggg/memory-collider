package redact

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// One string carrying every L1 shape at once: a run that masks only some of them
// is the failure this test exists for.
const l1Sample = `key sk-ant-abcdefghijklmnopqrstuvwx and sk-proj-abcdefghijklmnopqrstuvwxyz012345
token ghp_abcdefghijklmnopqrstuvwxyz01 and github_pat_abcdefghijklmnopqrstuvwxyz0123456789
aws AKIAIOSFODNN7EXAMPLE jwt eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.dozjgNryP4J3jVmNHl0w5N_XgL0n3I9PlFUP0THsR8U
header Bearer abcdefghijklmnopqrstuvwxyz012345
db postgres://user:hunter2@db.example.com:5432/app
host 10.20.30.40 and 172.16.5.9 and 192.168.1.20 and build.corp.internal
config: api_key = "aB3xK9mQ7pR2sT5vW8yZ1nL4"
`

func TestRedactMasksEveryL1Shape(t *testing.T) {
	clean, stats := RedactL1(l1Sample)
	for _, leaked := range []string{
		"sk-ant-abcdefghijklmnopqrstuvwx",
		"sk-proj-abcdefghijklmnopqrstuvwxyz012345",
		"ghp_abcdefghijklmnopqrstuvwxyz01",
		"github_pat_abcdefghijklmnopqrstuvwxyz0123456789",
		"AKIAIOSFODNN7EXAMPLE",
		"hunter2",
		"10.20.30.40",
		"172.16.5.9",
		"192.168.1.20",
		"build.corp.internal",
		"aB3xK9mQ7pR2sT5vW8yZ1nL4",
	} {
		if strings.Contains(clean, leaked) {
			t.Errorf("%q survived redaction:\n%s", leaked, clean)
		}
	}
	if stats.Secrets < 7 || stats.Network < 4 || stats.Entropy < 1 {
		t.Fatalf("stats undercount the sample: %+v", stats)
	}
}

func TestRedactIsIdempotent(t *testing.T) {
	once, _ := RedactL1(l1Sample)
	twice, stats := RedactL1(once)
	if twice != once {
		t.Fatalf("second pass changed the text:\n%s\n---\n%s", once, twice)
	}
	if stats.Secrets != 0 {
		t.Fatalf("a masked string re-triggered L1: %+v", stats)
	}
}

func TestLowEntropyCandidateIsLeftAlone(t *testing.T) {
	// A 24-character assignment that is a sentence, not a secret, must survive: the
	// entropy gate exists so prose does not become unreadable evidence.
	const prose = "token = aaaaaaaaaaaaaaaaaaaaaaaa"
	clean, stats := RedactL1(prose)
	if clean != prose {
		t.Fatalf("low-entropy value was masked: %q", clean)
	}
	if stats.Entropy != 0 {
		t.Fatalf("entropy counted on a non-secret: %+v", stats)
	}
}

func TestCustomTermsLongestFirstAndRegexes(t *testing.T) {
	engine, err := New(Options{
		EntropyEnabled: true,
		CustomTerms:    map[string]string{"Acme": "<CLIENT>", "AcmePayCore": "<PAYCORE>"},
		CustomRegexes:  []CustomRegex{{Name: "employee_id", Pattern: `\bEMP-\d{6}\b`, Replacement: "<EMPLOYEE_ID>"}},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	clean, stats := engine.Redact("AcmePayCore and Acme; EMP-123456")
	if strings.Contains(clean, "AcmePayCore") || strings.Contains(clean, "EMP-123456") {
		t.Fatalf("custom rules did not apply: %q", clean)
	}
	if !strings.Contains(clean, "<PAYCORE>") {
		t.Fatalf("the longest term must win: %q", clean)
	}
	// AcmePayCore + Acme + the EMP regex = three replacements.
	if stats.CustomTerm != 3 {
		t.Fatalf("custom term count = %d, want 3", stats.CustomTerm)
	}
}

func TestLoadDictionaryAndRejectBadRegex(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "redaction.yaml")
	body := "custom_terms:\n  \"AcmePayCore\": \"<PAYCORE>\"\ncustom_regexes:\n  - name: employee_id\n    pattern: '\\bEMP-\\d{6}\\b'\n    replacement: '<EMPLOYEE_ID>'\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	engine, regexes, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(regexes) != 1 || regexes[0].Name != "employee_id" {
		t.Fatalf("regexes = %+v", regexes)
	}
	clean, _ := engine.Redact("AcmePayCore EMP-654321")
	if clean != "<PAYCORE> <EMPLOYEE_ID>" {
		t.Fatalf("dictionary did not apply: %q", clean)
	}

	if err := os.WriteFile(path, []byte("custom_regexes:\n  - name: broken\n    pattern: '('\n    replacement: 'x'\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Load(path); err == nil {
		t.Fatal("an invalid pattern must be an error, not a weaker engine")
	}
}

func TestMissingDictionaryStillHasL1(t *testing.T) {
	engine, regexes, err := Load("")
	if err != nil {
		t.Fatalf("Load with no dictionary: %v", err)
	}
	if regexes != nil {
		t.Fatalf("regexes = %+v, want nil", regexes)
	}
	clean, stats := engine.Redact("AKIAIOSFODNN7EXAMPLE")
	if clean == "AKIAIOSFODNN7EXAMPLE" || stats.Secrets == 0 {
		t.Fatalf("L1 must not depend on the dictionary: %q %+v", clean, stats)
	}
}

func TestConfiguredDictionaryThatIsMissingIsAnError(t *testing.T) {
	// The old behaviour read ENOENT as "not configured", so a typo in
	// redaction.custom_rules_file ran the whole pipeline with the company terms
	// switched off and said nothing. A path the user did write must be there.
	path := filepath.Join(t.TempDir(), "absent.yaml")
	_, _, err := Load(path)
	if err == nil {
		t.Fatal("Load must refuse a named dictionary that does not exist")
	}
	if !strings.Contains(err.Error(), path) || !strings.Contains(err.Error(), "custom_rules_file") {
		t.Fatalf("the error must name the file and the setting: %v", err)
	}
	if _, err := LoadSpaces(path); err == nil {
		t.Fatal("LoadSpaces must refuse a named dictionary that does not exist")
	}
}

func TestHomeRelativeDictionaryIsExpanded(t *testing.T) {
	// 设计规格:287 documents the setting as "~/.memory-collider/redaction.yaml"; nothing
	// expanded the tilde, so the documented example silently masked only L1.
	home := t.TempDir()
	t.Setenv("HOME", home)
	// os.UserHomeDir reads USERPROFILE on Windows, not HOME.
	t.Setenv("USERPROFILE", home)
	dir := filepath.Join(home, ".memory-collider")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "redaction.yaml"), []byte("custom_terms:\n  \"AcmePayCore\": \"<PAYCORE>\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	spaces, err := LoadSpaces("~/.memory-collider/redaction.yaml")
	if err != nil {
		t.Fatalf("LoadSpaces(~/.memory-collider/redaction.yaml): %v", err)
	}
	clean, stats := spaces.Global().Redact("AcmePayCore is the client")
	if strings.Contains(clean, "AcmePayCore") || stats.CustomTerm != 1 {
		t.Fatalf("the home-relative dictionary did not apply: %q %+v", clean, stats)
	}
}

func TestEntropyRuleCoversJsonKeysAndEnvSuffixes(t *testing.T) {
	const sample = `{"api_key": "aB3xK9mQ7pR2sT5vW8yZ1nL4"}
AWS_SECRET_ACCESS_KEY=wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY
DB_PASSWORD_PROD="Tr0ub4dor3.S3cr3t!x9Zq"
`
	clean, stats := RedactL1(sample)
	for _, leaked := range []string{
		"aB3xK9mQ7pR2sT5vW8yZ1nL4",
		"wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY",
		"Tr0ub4dor3.S3cr3t!x9Zq",
	} {
		if strings.Contains(clean, leaked) {
			t.Errorf("%q survived redaction:\n%s", leaked, clean)
		}
	}
	// The key names are not secrets: a masked payload must still read as config.
	for _, key := range []string{"api_key", "AWS_SECRET_ACCESS_KEY", "DB_PASSWORD_PROD"} {
		if !strings.Contains(clean, key) {
			t.Errorf("masking damaged the key name %q:\n%s", key, clean)
		}
	}
	if stats.Entropy < 3 {
		t.Fatalf("entropy counted %d of the three values: %+v", stats.Entropy, stats)
	}
}

func TestCommonKeyPrefixesAndConnectionStringsAreMasked(t *testing.T) {
	leaks := map[string]string{
		"slack":       "xoxb-1234567890-abcdefghij",
		"google":      "AIzaSyD-1234567890abcdefghijklmnopqrstu",
		"stripe":      "sk_live_51H8xYzAbCdEfGhIjKlMn",
		"gitlab":      "glpat-abcdefghij0123456789",
		"huggingface": "hf_abcdefghijklmnopqrstuvwxyz123456",
		"npm":         "npm_abcdefghijklmnopqrstuvwxyz0123456789",
		"redis":       "s3cr3tPassw0rd",
	}
	sample := strings.Join([]string{
		"slack " + leaks["slack"],
		"google " + leaks["google"],
		"stripe " + leaks["stripe"],
		"gitlab " + leaks["gitlab"],
		"hf " + leaks["huggingface"],
		"npm " + leaks["npm"],
		"cache redis://:s3cr3tPassw0rd@cache.internal:6379",
	}, "\n")
	clean, _ := RedactL1(sample)
	for shape, leaked := range leaks {
		if strings.Contains(clean, leaked) {
			t.Errorf("%s token survived redaction:\n%s", shape, clean)
		}
	}
}

func TestTruncatedPrivateKeyIsMasked(t *testing.T) {
	// A log cut before the END marker is still a private key body; leaving it to
	// the complete-block rule would mask nothing at all.
	const truncated = "here is the dump\n-----BEGIN RSA PRIVATE KEY-----\nMIIEowIBAAKCAQEAw7bR9\n"
	clean, stats := RedactL1(truncated)
	if strings.Contains(clean, "MIIEowIBAAKCAQEAw7bR9") || stats.Secrets == 0 {
		t.Fatalf("truncated PEM survived:\n%s", clean)
	}
	// A complete block stops at its END marker: everything after it is unrelated.
	const complete = "-----BEGIN PRIVATE KEY-----\nMIIEowIBAAKCAQEAw7bR9\n-----END PRIVATE KEY-----\nthe rest of the transcript"
	clean, _ = RedactL1(complete)
	if strings.Contains(clean, "MIIEowIBAAKCAQEAw7bR9") {
		t.Fatalf("complete PEM survived:\n%s", clean)
	}
	if !strings.Contains(clean, "the rest of the transcript") {
		t.Fatalf("the block rule ate text past the END marker:\n%s", clean)
	}
}

func TestInternalDomainIsCaseInsensitive(t *testing.T) {
	clean, stats := RedactL1("deploy to GIT.CORP.INTERNAL and Build.LAN please")
	for _, leaked := range []string{"GIT.CORP.INTERNAL", "Build.LAN"} {
		if strings.Contains(clean, leaked) {
			t.Errorf("%q survived redaction: %q", leaked, clean)
		}
	}
	if stats.Network == 0 {
		t.Fatalf("no network mask counted: %+v", stats)
	}
}

func TestStatsTotalAndAdd(t *testing.T) {
	var total Stats
	total.Add(Stats{Secrets: 1, Network: 2})
	total.Add(Stats{Entropy: 3, CustomTerm: 4})
	if total.Total() != 10 {
		t.Fatalf("Total = %d", total.Total())
	}
}
