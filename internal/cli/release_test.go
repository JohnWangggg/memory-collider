package cli

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
	"unicode"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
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
		"go run ./cmd/collider eval --value",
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

// TestReferenceDocumentsTheCommandSurface makes the README's "all flags" claim
// mechanical. It does not try to parse prose: a command or flag is covered when
// its exact spelling appears in both reference manuals. That is a low bar, but
// it is the bar that catches the real failure mode — a new command or flag that
// never becomes visible to users at all.
func TestReferenceDocumentsTheCommandSurface(t *testing.T) {
	commands := map[string]bool{}
	flags := map[string]bool{"--home": true}
	var visit func(path string, cmd *cobra.Command)
	visit = func(path string, cmd *cobra.Command) {
		commands[path] = true
		cmd.NonInheritedFlags().VisitAll(func(flag *pflag.Flag) {
			if flag.Hidden || flag.Name == "help" {
				return
			}
			flags["--"+flag.Name] = true
		})
		for _, child := range cmd.Commands() {
			if child.Hidden {
				continue
			}
			visit(path+" "+child.Name(), child)
		}
	}
	for _, cmd := range NewRootCmd().Commands() {
		if cmd.Hidden {
			continue
		}
		visit("collider "+cmd.Name(), cmd)
	}

	for _, document := range []struct {
		path string
		body string
	}{
		{"docs/reference.zh.md", readRepoFile(t, "docs/reference.zh.md")},
		{"docs/reference.en.md", readRepoFile(t, "docs/reference.en.md")},
	} {
		var missing []string
		for command := range commands {
			if !mentionsToken(document.body, command) {
				missing = append(missing, command)
			}
		}
		for flag := range flags {
			if !mentionsToken(document.body, flag) {
				missing = append(missing, flag)
			}
		}
		if len(missing) != 0 {
			sort.Strings(missing)
			t.Fatalf("%s does not document the command surface: %s", document.path, strings.Join(missing, ", "))
		}
	}
}

func mentionsToken(body, token string) bool {
	for start := 0; ; {
		index := strings.Index(body[start:], token)
		if index < 0 {
			return false
		}
		index += start
		end := index + len(token)
		if end == len(body) {
			return true
		}
		next := body[end]
		if (next < 'a' || next > 'z') && (next < 'A' || next > 'Z') && (next < '0' || next > '9') && next != '-' {
			return true
		}
		start = end
	}
}

// TestReadmeReferenceAnchorsExist keeps the README links honest. GitHub's
// anchor algorithm is simple enough for the headings used here: lowercase,
// whitespace becomes hyphens, punctuation other than hyphen/underscore drops.
func TestReadmeReferenceAnchorsExist(t *testing.T) {
	for _, readme := range []string{"README.md", "README.zh.md"} {
		body := readRepoFile(t, readme)
		links := regexp.MustCompile(`\((docs/reference\.(?:zh|en)\.md)#([^)]+)\)`).FindAllStringSubmatch(body, -1)
		if len(links) == 0 {
			t.Fatalf("%s links no reference anchors", readme)
		}
		for _, link := range links {
			reference := readRepoFile(t, filepath.Join("docs", filepath.Base(link[1])))
			heading := headingForAnchor(reference, link[2])
			if strings.HasPrefix(heading, "<missing") {
				t.Fatalf("%s links %s#%s, but that heading does not exist", readme, link[1], link[2])
			}
		}
	}
}

func headingForAnchor(reference, anchor string) string {
	for _, line := range strings.Split(reference, "\n") {
		if !strings.HasPrefix(line, "## ") {
			continue
		}
		heading := strings.TrimSpace(strings.TrimPrefix(line, "## "))
		if githubAnchor(heading) == anchor {
			return heading
		}
	}
	return "<missing heading for " + anchor + ">"
}

func githubAnchor(heading string) string {
	var out strings.Builder
	lastHyphen := false
	for _, r := range strings.ToLower(heading) {
		switch {
		case unicode.IsSpace(r):
			if !lastHyphen {
				out.WriteByte('-')
				lastHyphen = true
			}
		case unicode.IsLetter(r) || unicode.IsDigit(r) || r == '-' || r == '_':
			out.WriteRune(r)
			lastHyphen = r == '-'
		}
	}
	return strings.Trim(out.String(), "-")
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
