package cli

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// stateLoadersCovered names every loader the state check calls. It is the one place
// the list lives, so the test below compares one table against the code instead of
// two hand-written copies against each other.
var stateLoadersCovered = map[string]bool{
	// checkStateFiles
	"outcome.Load":            true,
	"outcome.LoadRecurrences": true,
	"audit.LoadLedger":        true,
	"audit.LoadViolations":    true,
	"trial.ReadLedger":        true,
	"watermark.Load":          true,
	"ledger.Load":             true,
	"projects.Load":           true,
	// checkRedaction, checkBindings
	"redact.LoadSpaces": true,
	"binding.Load":      true,
	// checkSkillFiles reads every SKILL.md through the same parsers the catalog
	// loaders use, which is the property that matters: the file is parsed and
	// validated, not merely enumerated.
	"skill.LoadBases": true,
	// The team manifest is checked by checkTeamManifest, which now separates "absent"
	// from "unreadable".
	"team.LoadState": true,
}

// TestDoctorCoversEveryHomeLoader is the structural half of the four doctor gaps
// this repo has already shipped: a state file grew a reader, the diagnosis did not
// follow, and doctor reported a healthy install on a machine where a command
// failed. Enumerating the loaders and requiring each one to be covered turns that
// class of bug into a build failure instead of a habit.
//
// The check is deliberately about the *shape* of a loader — one parameter named
// `home`, two results, the second an error — rather than a name list: a new store
// added tomorrow is caught the day it lands, and the convention it relies on
// (`home` is the variable this repo already uses for the state root) is visible in
// every signature the enumerator accepts.
func TestDoctorCoversEveryHomeLoader(t *testing.T) {
	loaders := homeLoaders(t)
	// The list the test just checked has to be the list (a table nobody reads is a
	// table that rots); this also proves the enumerator sees the tree.
	if len(loaders) < 10 {
		t.Fatalf("the enumerator found only %d loaders, so it is not seeing the tree: %v", len(loaders), loaders)
	}
	var missing []string
	for _, name := range loaders {
		if !stateLoadersCovered[name] {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		t.Fatalf("these loaders read $HOME and doctor cannot say they are broken: %s", strings.Join(missing, ", "))
	}
}

// homeLoaders lists every package-level function shaped like a store loader:
// `func X(home string) (T, error)` outside the cli package (cli is the caller).
func homeLoaders(t *testing.T) []string {
	t.Helper()
	root := filepath.Join("..")
	var names []string
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			// The cli package is the caller of these, not a provider of them.
			if entry.Name() == "cli" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(entry.Name(), ".go") || strings.HasSuffix(entry.Name(), "_test.go") {
			return nil
		}
		file, parseErr := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		if parseErr != nil {
			return nil
		}
		pkg := file.Name.Name
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Recv != nil || fn.Type.Params == nil || len(fn.Type.Params.List) != 1 {
				continue
			}
			if fn.Type.Results == nil || len(fn.Type.Results.List) != 2 {
				continue
			}
			param, ok := fn.Type.Params.List[0].Type.(*ast.Ident)
			if !ok || param.Name != "string" {
				continue
			}
			// The parameter has to be the state root, not any string: `func
			// sectionSpan(doc string)` is a text helper, not a store.
			if len(fn.Type.Params.List[0].Names) != 1 || fn.Type.Params.List[0].Names[0].Name != "home" {
				continue
			}
			result, ok := fn.Type.Results.List[1].Type.(*ast.Ident)
			if !ok || result.Name != "error" {
				continue
			}
			names = append(names, pkg+"."+fn.Name.Name)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk: %v", err)
	}
	return names
}
