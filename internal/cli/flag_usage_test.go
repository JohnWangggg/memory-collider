package cli

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"testing"
)

// pflag splits a usage string on spaces and treats the first word as the flag's
// argument name, so `--days collider patrol` is what `--help` prints when the usage
// was written as "trace window handed to `collider patrol`". The flag then reads as a
// command to run rather than a value to supply.
//
// The check is on the shape of the string (a backtick), not on its meaning: every
// usage string in this package describes a value, and a backtick is the syntax that
// turns part of it into a placeholder.
func TestFlagUsageStringsDescribeValuesNotCommands(t *testing.T) {
	paths, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatalf("glob: %v", err)
	}
	var offenders []string
	for _, path := range paths {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		file, parseErr := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		if parseErr != nil {
			t.Fatalf("parse %s: %v", path, parseErr)
		}
		ast.Inspect(file, func(node ast.Node) bool {
			call, ok := node.(*ast.CallExpr)
			if !ok || len(call.Args) < 3 {
				return true
			}
			selector, ok := call.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			// Flags().Bool("x", false, "usage") / StringVar(&v, "x", "", "usage")
			if selector.Sel.Name != "Bool" && selector.Sel.Name != "String" && selector.Sel.Name != "Int" &&
				selector.Sel.Name != "BoolVar" && selector.Sel.Name != "StringVar" && selector.Sel.Name != "IntVar" {
				return true
			}
			literal, ok := call.Args[len(call.Args)-1].(*ast.BasicLit)
			if !ok || literal.Kind != token.STRING {
				return true
			}
			usage := literal.Value
			if strings.Contains(usage, "`") {
				name := ""
				for _, arg := range call.Args {
					if lit, ok := arg.(*ast.BasicLit); ok && lit.Kind == token.STRING && lit.Value != usage {
						name = strings.Trim(lit.Value, `"`)
					}
				}
				offenders = append(offenders, filepath.Base(path)+":"+name+" "+usage)
			}
			return true
		})
	}
	if len(offenders) > 0 {
		t.Fatalf("usage strings with a backtick render as `--flag <word>` in --help: %s", strings.Join(offenders, "; "))
	}
}
