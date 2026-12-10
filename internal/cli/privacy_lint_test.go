package cli

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// privacyPredicates are the functions that decide whether conversation text may
// leave the machine. Their result is the decision: a call whose value is dropped
// disables the gate while still looking like the gate ran — which is exactly how
// the --from-stage1 resume leaked confirmed-local clusters to Stage 2. The rule
// used to live in prose, and prose does not fail a build.
var privacyPredicates = map[string]string{
	"checkProjectsReadOnly":    "answers the project privacy verdict without persisting registry changes",
	"filterWithheldThreads":    "drops the threads a remote run must keep home",
	"settleProjects":           "answers which projects are locked, and stops a remote run for an unconfirmed one",
	"settleCheckpointProjects": "answers the same for a --from-stage1 checkpoint",
	"SendableClusters":         "drops the clusters a remote Stage 2 must not receive",
	"SendableGraphSnapshot":    "withholds a space's graph snapshot when a privacy space would leave the machine",
}

// TestProductionNeverDiscardsAPrivacyDecision is the lint: no production file may
// call a privacy predicate as a bare statement, or assign its whole result to
// blanks. Both spellings throw the decision away without a compile error.
//
// The check is syntactic on purpose. A decision laundered through another
// variable (`_ = locked` after `locked, err := settleProjects(...)`) is not
// caught here — following it is dataflow, and a name-matching heuristic would
// be worse than saying plainly what this does and does not cover.
func TestProductionNeverDiscardsAPrivacyDecision(t *testing.T) {
	root := filepath.Clean(filepath.Join("..", ".."))
	var offenders []string
	for _, subdir := range []string{"cmd", "internal"} {
		base := filepath.Join(root, subdir)
		err := filepath.WalkDir(base, func(path string, entry os.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") || strings.HasSuffix(entry.Name(), "_test.go") {
				return nil
			}
			fset := token.NewFileSet()
			file, err := parser.ParseFile(fset, path, nil, 0)
			if err != nil {
				return err
			}
			offenders = append(offenders, discardedDecisionOffenders(path, fset, file)...)
			return nil
		})
		if err != nil {
			t.Fatalf("scan %s: %v", base, err)
		}
	}
	if len(offenders) != 0 {
		t.Fatalf("a privacy decision was discarded at: %s", strings.Join(offenders, ", "))
	}
}

// The lint has to be able to fail, or it is decoration. Both spellings are
// fixtures here: a bare call, and an assignment into blanks.
func TestThePrivacyLintSeesBothWaysToDiscardADecision(t *testing.T) {
	src := `package fixture

func keepAway(cmd, threads, withheld) {
	filterWithheldThreads(cmd, threads, withheld)
	threads, report := filterWithheldThreads(cmd, threads, withheld)
	_, _ = SendableClusters(threads, withheld)
	kept, dropped := SendableClusters(threads, withheld)
	settleProjects(threads)
	_ = settleCheckpointProjects(cmd)
}`
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "fixture.go", src, 0)
	if err != nil {
		t.Fatalf("parse fixture: %v", err)
	}
	offenders := discardedDecisionOffenders("fixture.go", fset, file)
	want := []string{
		"fixture.go:4 filterWithheldThreads",
		"fixture.go:6 SendableClusters",
		"fixture.go:8 settleProjects",
		"fixture.go:9 settleCheckpointProjects",
	}
	if len(offenders) != len(want) {
		t.Fatalf("offenders = %v, want %v", offenders, want)
	}
	for i, offender := range offenders {
		if !strings.HasPrefix(offender, want[i]) {
			t.Fatalf("offender %d = %q, want prefix %q", i, offender, want[i])
		}
	}
}

// discardedDecisionOffenders reports every site that throws a privacy decision
// away: a call standing alone as a statement, or one assigned entirely to blanks.
func discardedDecisionOffenders(path string, fset *token.FileSet, file *ast.File) []string {
	var offenders []string
	record := func(node ast.Node, name string) {
		offenders = append(offenders, filepath.Base(path)+":"+strconv.Itoa(fset.Position(node.Pos()).Line)+" "+name)
	}
	ast.Inspect(file, func(node ast.Node) bool {
		switch statement := node.(type) {
		case *ast.ExprStmt:
			call, ok := statement.X.(*ast.CallExpr)
			if !ok {
				return true
			}
			name := calledName(call)
			if _, guarded := privacyPredicates[name]; guarded {
				record(call, name)
			}
		case *ast.AssignStmt:
			if !allBlank(statement.Lhs) {
				return true
			}
			for _, value := range statement.Rhs {
				call, ok := value.(*ast.CallExpr)
				if !ok {
					continue
				}
				if name := calledName(call); name != "" {
					if _, guarded := privacyPredicates[name]; guarded {
						record(call, name)
					}
				}
			}
		}
		return true
	})
	return offenders
}

func calledName(call *ast.CallExpr) string {
	switch fun := call.Fun.(type) {
	case *ast.Ident:
		return fun.Name
	case *ast.SelectorExpr:
		return fun.Sel.Name
	}
	return ""
}

func allBlank(expressions []ast.Expr) bool {
	if len(expressions) == 0 {
		return false
	}
	for _, expression := range expressions {
		ident, ok := expression.(*ast.Ident)
		if !ok || ident.Name != "_" {
			return false
		}
	}
	return true
}
