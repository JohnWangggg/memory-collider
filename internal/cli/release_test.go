package cli

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// The release wiring is the one part of the repository no test could reach
// before: it never runs on a developer machine and the CI file only runs on
// GitHub. These tests read it as data and check the two claims it makes.

// Tests run with the package directory as the working directory.
const repoRoot = "../.."

// TestGoreleaserNamesAVariableThatExists catches the silent failure of a moved
// or mistyped -X target: the release still builds, and every binary carries
// the compile-time default while the tag says otherwise.
func TestGoreleaserNamesAVariableThatExists(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(repoRoot, ".goreleaser.yaml"))
	if err != nil {
		t.Fatalf("read .goreleaser.yaml: %v", err)
	}

	var config struct {
		Builds []struct {
			Ldflags []string `yaml:"ldflags"`
		} `yaml:"builds"`
	}
	if err := yaml.Unmarshal(raw, &config); err != nil {
		t.Fatalf("parse .goreleaser.yaml: %v", err)
	}

	pattern := regexp.MustCompile(`-X\s+(\S+?)=`)
	found := 0
	for _, build := range config.Builds {
		for _, flag := range build.Ldflags {
			for _, match := range pattern.FindAllStringSubmatch(flag, -1) {
				found++
				target := match[1]
				slash := strings.LastIndex(target, ".")
				if slash < 0 {
					t.Fatalf("ldflags -X %q has no package.Variable shape", target)
				}
				pkgPath, name := target[:slash], target[slash+1:]
				if err := assertStringVar(t, pkgPath, name); err != nil {
					t.Fatalf("ldflags -X %s.%s: %v (the release would silently ship the default version)", pkgPath, name, err)
				}
			}
		}
	}
	if found == 0 {
		t.Fatal(".goreleaser.yaml sets no -X ldflag; the binary cannot learn its version")
	}
}

// assertStringVar parses the package named by pkgPath and requires a settable
// package-level string variable called name.
func assertStringVar(t *testing.T, pkgPath, name string) error {
	t.Helper()

	dir := filepath.Join(repoRoot, strings.TrimPrefix(pkgPath, "github.com/johnwangggg/memory-collider/"))
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}

	fset := token.NewFileSet()
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") || strings.HasSuffix(entry.Name(), "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, filepath.Join(dir, entry.Name()), nil, 0)
		if err != nil {
			return err
		}
		for _, decl := range file.Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok || gen.Tok != token.VAR {
				continue
			}
			for _, spec := range gen.Specs {
				value, ok := spec.(*ast.ValueSpec)
				if !ok {
					continue
				}
				for index, ident := range value.Names {
					if ident.Name != name {
						continue
					}
					if !declaresString(value, index, entry.Name()) {
						return os.ErrInvalid
					}
					return nil
				}
			}
		}
	}
	return os.ErrNotExist
}

// declaresString reports whether the spec gives this name a string type, either
// explicitly or through a string literal.
func declaresString(spec *ast.ValueSpec, index int, file string) bool {
	if spec.Type != nil {
		ident, ok := spec.Type.(*ast.Ident)
		return ok && ident.Name == "string"
	}
	if index < len(spec.Values) {
		if _, ok := spec.Values[index].(*ast.BasicLit); ok {
			lit, isLit := spec.Values[index].(*ast.BasicLit)
			return isLit && lit.Kind == token.STRING
		}
	}
	_ = file
	return false
}

// TestCIAndMakefileRunTheSameGates enforces the claim at the top of the Makefile
// and the top of ci.yml: every gate a maintainer runs by hand also runs on every
// push. A check added to one and not the other is a green PR that breaks main.
func TestCIAndMakefileRunTheSameGates(t *testing.T) {
	makefile := collapse(strings.ReplaceAll(readRepoFile(t, "Makefile"), "$(GO)", "go"))

	gates := []string{
		"gofmt -l internal cmd",
		"go vet ./...",
		"go test -race -count=1 ./...",
		`python3 -m unittest discover -s phase0 -p "test_*.py"`,
		"go run ./cmd/collider eval",
		"go run ./cmd/collider eval --bloat",
	}
	// Each gate must exist in the Makefile at all...
	for _, gate := range gates {
		if !strings.Contains(makefile, collapse(gate)) {
			t.Fatalf("gate %q is missing from the Makefile", gate)
		}
	}

	// ...and every one of them must appear in a CI step.
	ci := collapse(readRepoFile(t, ".github/workflows/ci.yml"))
	for _, gate := range gates {
		if !strings.Contains(ci, collapse(gate)) {
			t.Fatalf("gate %q runs in `make check` but not in CI", gate)
		}
	}

	for _, target := range []string{"linux/amd64", "linux/arm64", "darwin/arm64", "windows/amd64"} {
		goos := target[:strings.Index(target, "/")]
		if !strings.Contains(ci, "goos: "+goos) {
			t.Fatalf("cross-compile target %s is missing from the CI matrix", target)
		}
	}
}

// TestReleaseTagsExactlyWhatItPublishes: goreleaser reads the version from the
// tag, so the tag must be the only thing that decides it.
func TestReleaseTagsExactlyWhatItPublishes(t *testing.T) {
	makefile := collapse(strings.ReplaceAll(readRepoFile(t, "Makefile"), "$(GO)", "go"))
	if !strings.Contains(makefile, `git tag -a "v$(VERSION)"`) {
		t.Fatal("`make release` no longer tags v$(VERSION); the tag and the binary can disagree")
	}
	if !strings.Contains(makefile, "goreleaser release --clean") {
		t.Fatal("`make release` no longer calls goreleaser")
	}

	config := readRepoFile(t, ".goreleaser.yaml")
	if !strings.Contains(config, "{{ .Version }}") {
		t.Fatal(".goreleaser.yaml does not take its version from the tag")
	}
	if regexp.MustCompile(`(?m)^\s*-\s+\d+\.\d+\.\d+`).MatchString(config) {
		t.Fatal(".goreleaser.yaml pins a literal version somewhere")
	}
}

func readRepoFile(t *testing.T, rel string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(repoRoot, rel))
	if err != nil {
		t.Fatalf("read %s: %v", rel, err)
	}
	return string(raw)
}

// collapse folds whitespace so a command indented by a YAML block scalar and one
// split across a shell continuation compare equal.
func collapse(s string) string {
	return strings.Join(strings.Fields(s), " ")
}
