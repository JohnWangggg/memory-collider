package paths

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/johnwangggg/memory-collider/internal/testutil"
)

func TestWriteFileReplacesTheWholeFileAndKeepsTheMode(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state", "deep", "file.json")
	if err := WriteFile(path, []byte(`{"long":"aaaaaaaaaaaaaaaaaaaa"}`), filePerm); err != nil {
		t.Fatalf("write: %v", err)
	}
	// A shorter payload must not leave the tail of the previous one behind: that
	// is what a plain truncating write gets wrong when it is not atomic.
	if err := WriteFile(path, []byte(`{}`), filePerm); err != nil {
		t.Fatalf("overwrite: %v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if string(raw) != "{}" {
		t.Fatalf("content = %q, want the second payload only", raw)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	testutil.ExpectMode(t, info, filePerm)
}

func TestWriteFileLeavesNoTemporaryFilesBehind(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "artifact")
	for i := 0; i < 3; i++ {
		if err := WriteFile(path, []byte(strings.Repeat("x", i+1)), filePerm); err != nil {
			t.Fatalf("write %d: %v", i, err)
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read dir: %v", err)
	}
	if len(entries) != 1 {
		names := make([]string, 0, len(entries))
		for _, entry := range entries {
			names = append(names, entry.Name())
		}
		t.Fatalf("directory holds %v, want only the artifact", names)
	}
}

func TestWriteFileHonorsTheExecutableBit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "scripts", "check.sh")
	if err := WriteFile(path, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatalf("write: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	testutil.ExpectMode(t, info, 0o755)
}

func TestWriteFileReplacesASymlinkInsteadOfWritingThroughIt(t *testing.T) {
	dir := t.TempDir()
	outside := filepath.Join(dir, "outside.txt")
	if err := os.WriteFile(outside, []byte("untouched"), filePerm); err != nil {
		t.Fatalf("seed: %v", err)
	}
	link := filepath.Join(dir, "artifact")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := WriteFile(link, []byte("new"), filePerm); err != nil {
		t.Fatalf("write: %v", err)
	}
	if raw, err := os.ReadFile(outside); err != nil || string(raw) != "untouched" {
		t.Fatalf("the target of the link was rewritten: %q (err %v)", raw, err)
	}
	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("the link survived the write: %v (err %v)", info.Mode(), err)
	}
}

// A reader that opens the file at any moment must see one whole payload, never a
// half-written one: that is the difference between rename and a truncating write.
func TestAConcurrentReaderNeverSeesAHalfFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows locks a destination while another handle has it open, so rename replacement cannot race an open reader")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "lockfile.json")

	small := []byte(strings.Repeat("a", 4096))
	large := []byte(strings.Repeat("b", 512*1024))
	if err := WriteFile(path, small, filePerm); err != nil {
		t.Fatalf("seed: %v", err)
	}

	stop := make(chan struct{})
	var problem atomic.Value
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			default:
			}
			raw, err := os.ReadFile(path)
			if err != nil {
				problem.Store("read: " + err.Error())
				return
			}
			if len(raw) != len(small) && len(raw) != len(large) {
				problem.Store(fmt.Sprintf("a reader saw %d bytes; the file is %d or %d", len(raw), len(small), len(large)))
				return
			}
		}
	}()

	for i := 0; i < 20; i++ {
		payload := small
		if i%2 == 0 {
			payload = large
		}
		if err := WriteFile(path, payload, filePerm); err != nil {
			t.Fatalf("write %d: %v", i, err)
		}
	}
	close(stop)
	<-done

	if reason, ok := problem.Load().(string); ok && reason != "" {
		t.Fatalf("the write is not atomic: %s", reason)
	}
}

// Production files must not bypass the atomic writer when they replace bytes a
// reader can observe. This test is the lint: the invariant used to live only in
// contributor prose, which meant direct writes and hand-rolled temp/sync/rename
// copies kept reappearing in state and target writes. The lint is semantic about
// open modes rather than banning the os package wholesale: read-only handles,
// append-only ledgers and O_EXCL create-new locks do not replace an existing
// file. CreateTemp alone is likewise only a private temporary file; Rename stays
// banned outside the helper because renaming over a visible path is the exact
// operation the helper owns.
func TestProductionWritesGoThroughAtomicHelper(t *testing.T) {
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
			// atomic.go is the implementation of the helper being enforced; every
			// other production file is a caller, not an exception.
			if filepath.Clean(path) == filepath.Join(root, "internal", "paths", "atomic.go") {
				return nil
			}
			fset := token.NewFileSet()
			file, err := parser.ParseFile(fset, path, nil, 0)
			if err != nil {
				return err
			}
			offenders = append(offenders, directWriteOffenders(path, fset, file)...)
			return nil
		})
		if err != nil {
			t.Fatalf("scan %s: %v", base, err)
		}
	}
	if len(offenders) != 0 {
		t.Fatalf("production writes must use paths.WriteFile/WriteSecretFile; direct write primitives at: %s", strings.Join(offenders, ", "))
	}
}

func directWriteOffenders(path string, fset *token.FileSet, file *ast.File) []string {
	osNames := map[string]bool{}
	for _, imported := range file.Imports {
		if strings.Trim(imported.Path.Value, "\"") != "os" {
			continue
		}
		name := "os"
		if imported.Name != nil {
			name = imported.Name.Name
		}
		osNames[name] = true
	}

	var offenders []string
	ast.Inspect(file, func(node ast.Node) bool {
		call, ok := node.(*ast.CallExpr)
		if !ok {
			return true
		}
		selector, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		ident, ok := selector.X.(*ast.Ident)
		if !ok || !osNames[ident.Name] {
			return true
		}

		offender := ""
		switch selector.Sel.Name {
		case "WriteFile", "Create", "Rename":
			offender = "os." + selector.Sel.Name
		case "OpenFile":
			if openFileCanReplaceBytes(call, osNames) {
				offender = "os.OpenFile"
			}
		}
		if offender != "" {
			pos := fset.Position(call.Pos())
			offenders = append(offenders, fmt.Sprintf("%s:%d %s", path, pos.Line, offender))
		}
		return true
	})
	return offenders
}

// openFileCanReplaceBytes classifies the write mode, not the mere presence of
// OpenFile. O_APPEND ledgers and O_EXCL lock creation are safe exceptions;
// truncation, in-place overwrite and flags the lint cannot prove safe are not.
func openFileCanReplaceBytes(call *ast.CallExpr, osNames map[string]bool) bool {
	if len(call.Args) < 2 {
		return false
	}
	if consoleDevice(call.Args[0]) {
		return false
	}
	flags, ok := openFileFlags(call.Args[1], osNames)
	if !ok {
		return true
	}
	if flags["O_TRUNC"] {
		return true
	}
	writable := flags["O_WRONLY"] || flags["O_RDWR"]
	if !writable {
		return false
	}
	if flags["O_APPEND"] {
		return false
	}
	if flags["O_CREATE"] && flags["O_EXCL"] {
		return false
	}
	return true
}

func openFileFlags(expr ast.Expr, osNames map[string]bool) (map[string]bool, bool) {
	switch value := expr.(type) {
	case *ast.SelectorExpr:
		ident, ok := value.X.(*ast.Ident)
		if ok && osNames[ident.Name] && strings.HasPrefix(value.Sel.Name, "O_") {
			return map[string]bool{value.Sel.Name: true}, true
		}
	case *ast.ParenExpr:
		return openFileFlags(value.X, osNames)
	case *ast.BinaryExpr:
		if value.Op != token.OR {
			return nil, false
		}
		left, ok := openFileFlags(value.X, osNames)
		if !ok {
			return nil, false
		}
		right, ok := openFileFlags(value.Y, osNames)
		if !ok {
			return nil, false
		}
		for flag := range right {
			left[flag] = true
		}
		return left, true
	case *ast.BasicLit:
		if value.Kind == token.INT {
			parsed, err := strconv.ParseInt(value.Value, 0, 64)
			if err == nil && parsed == 0 {
				return map[string]bool{}, true
			}
		}
	}
	return nil, false
}

func consoleDevice(expr ast.Expr) bool {
	literal, ok := expr.(*ast.BasicLit)
	if !ok || literal.Kind != token.STRING {
		return false
	}
	value, err := strconv.Unquote(literal.Value)
	if err != nil {
		return false
	}
	return value == "/dev/tty" || value == "CONIN$" || value == "CONOUT$"
}

func TestDirectWriteLintClassifiesOpenFileByWriteSemantics(t *testing.T) {
	for _, test := range []struct {
		name string
		call string
		want bool
	}{
		{"append-only ledger", `os.OpenFile("state/events.jsonl", os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)`, false},
		{"create-new lock", `os.OpenFile("state/run.lock", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)`, false},
		{"read-only handle", `os.OpenFile("state/events.jsonl", os.O_RDONLY, 0)`, false},
		{"console device", `os.OpenFile("/dev/tty", os.O_RDWR, 0)`, false},
		{"truncating open", `os.OpenFile("state/events.jsonl", os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)`, true},
		{"in-place overwrite", `os.OpenFile("state/events.jsonl", os.O_CREATE|os.O_WRONLY, 0o600)`, true},
		{"unresolved flags", `os.OpenFile("state/events.jsonl", flags, 0o600)`, true},
		{"plain create", `os.Create("state/events.jsonl")`, true},
		{"visible rename", `os.Rename("state/.tmp", "state/events.jsonl")`, true},
		{"private temporary file", `os.CreateTemp("", "review-*")`, false},
		{"write file", `os.WriteFile("state/events.jsonl", nil, 0o600)`, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			source := "package fixture\nimport \"os\"\nfunc fixture(flags int) {\n" + test.call + "\n}\n"
			fset := token.NewFileSet()
			file, err := parser.ParseFile(fset, "fixture.go", source, 0)
			if err != nil {
				t.Fatalf("parse fixture: %v", err)
			}
			offenders := directWriteOffenders("fixture.go", fset, file)
			if got := len(offenders) != 0; got != test.want {
				t.Fatalf("offender = %v (%v), want %v", got, offenders, test.want)
			}
		})
	}
}
