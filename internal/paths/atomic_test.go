package paths

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"runtime"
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

// Production files must not bypass the atomic writer. This test is the lint:
// the invariant used to live only in contributor prose, which meant direct
// writes and hand-rolled temp/sync/rename copies kept reappearing in state and
// target writes. Append-only ledgers are intentionally outside this lint: they
// never replace a file a reader can observe half-written.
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
			blocked := map[string]bool{"WriteFile": true, "CreateTemp": true, "Rename": true}
			ast.Inspect(file, func(node ast.Node) bool {
				call, ok := node.(*ast.SelectorExpr)
				if !ok || !blocked[call.Sel.Name] {
					return true
				}
				ident, ok := call.X.(*ast.Ident)
				if ok && osNames[ident.Name] {
					pos := fset.Position(call.Pos())
					offenders = append(offenders, fmt.Sprintf("%s:%d os.%s", path, pos.Line, call.Sel.Name))
				}
				return true
			})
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
