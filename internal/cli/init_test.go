package cli

import (
	"os"
	"strings"
	"testing"

	"github.com/johnwangggg/memory-collider/internal/paths"
)

// `init --force` rewrites config.yaml; it must never rewrite a dictionary the
// user wrote by hand. The old code called WriteSecretFile unconditionally and
// the terms were gone with no undo.
func TestInitForceKeepsTheHandWrittenRedactionDictionary(t *testing.T) {
	home := setupHome(t)
	path := paths.RedactionFile(home)
	custom := "# terms this team must never send\ncustom_terms:\n  \"acme-internal\": \"<CLIENT>\"\n"
	if err := os.WriteFile(path, []byte(custom), 0o600); err != nil {
		t.Fatalf("write redaction: %v", err)
	}

	out, errOut, err := runCLI(t, "init", "--force")
	if err != nil {
		t.Fatalf("init --force: %v\n%s", err, errOut)
	}
	if !strings.Contains(out, "kept "+path) || !strings.Contains(out, "never overwritten") {
		t.Fatalf("the skip must be stated, not silent:\n%s", out)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read redaction: %v", err)
	}
	if string(got) != custom {
		t.Fatalf("redaction.yaml was rewritten:\n%s", got)
	}
}

// A fresh home still gets the default dictionary; only an existing file is kept.
func TestInitWritesTheDefaultRedactionDictionaryOnce(t *testing.T) {
	home := setupHome(t)
	raw, err := os.ReadFile(paths.RedactionFile(home))
	if err != nil {
		t.Fatalf("read redaction: %v", err)
	}
	if !strings.Contains(string(raw), "custom_terms:") {
		t.Fatalf("the default dictionary must be seeded:\n%s", raw)
	}
}
