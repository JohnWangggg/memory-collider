package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/johnwangggg/memory-collider/internal/paths"
	"github.com/johnwangggg/memory-collider/internal/rulever"
)

// transaction is one run's set of file writes: the canonical skill files and the
// compiled targets together, under one history stamp.
//
// Before this type, apply wrote its canonical backups under a stamp of its own and
// installSkills wrote the targets under a second stamp it allocated for itself. Two
// stamps meant `collider rollback <stamp>` could only ever restore half of one run, and
// the half it left behind was the one with the patch in it.
//
// Every write is numbered and planned against the bytes this run has already
// committed, so a skill set that shares one AGENTS.md composes into one file
// instead of the last block winning, and `--dry-run` previews exactly what a real
// run would write without touching the disk.
type transaction struct {
	home   string
	stamp  string
	dryRun bool
	files  []txnFile
	// pending is the in-memory view of every path this run has already planned.
	// Reading through it is what makes a second skill's fenced block land beside
	// the first one's rather than replace it.
	pending map[string][]byte
	// written is what collider last put at each path, loaded once per run. It is what
	// makes an overwrite of a hand-edited target a refusal instead of a loss.
	written *writtenState
}

// txnFile is one row of history/<stamp>/manifest.json. The field names match the
// earlier manifest so a stamp written by an older binary still rolls back.
type txnFile struct {
	Seq      int    `json:"seq"`
	Skill    string `json:"skill,omitempty"`
	Target   string `json:"target"`
	Scope    string `json:"scope,omitempty"`
	Path     string `json:"path"`
	Action   string `json:"action"` // create | update | skip | refuse
	Backup   string `json:"backup,omitempty"`
	HashFrom string `json:"hash_from,omitempty"`
	HashTo   string `json:"hash_to,omitempty"`
	Mode     uint32 `json:"mode,omitempty"`

	// expectHash is the bytes the planner saw when it built this row. Staging
	// re-reads the disk and refuses when it finds something else: the plan and
	// the write are separated by a whole stage 2 run, and a target someone edited
	// in between must not be silently overwritten.
	expectHash string `json:"-"`

	// owned is set on rows that replace a whole file the compiler owns. Staging
	// then also checks the last bytes collider wrote there: a mismatch means a hand
	// edit this run would erase.
	owned bool `json:"-"`

	// detachPath is an external symlink the `copy_detach` policy replaces with a
	// real copy. The link is removed before the write: `os.WriteFile` through a
	// symlinked directory lands in somebody else's tree, and removing
	// `<dir>/SKILL.md` through the link would delete their file.
	detachPath string `json:"-"`
}

// installManifest is the file on disk. Files are in write order; rollback replays
// them in reverse so the first bytes a run overwrote are the last thing restored.
type installManifest struct {
	Stamp string    `json:"stamp"`
	At    string    `json:"at"`
	Files []txnFile `json:"files"`
}

// lockWait is how long a second run waits for the first. Long enough to let a
// scheduled patrol finish, short enough that a human sees the error instead of
// concluding the command hung. A variable so a test can shorten it: waiting two
// minutes inside a unit test is not a test, it is a stall.
var lockWait = 2 * time.Minute

// lockRun makes a writing command single-flight. A dry run takes no lock: it
// writes nothing, and waiting behind another run is exactly when a preview is
// most useful.
func lockRun(home string, dryRun bool) (func(), error) {
	if dryRun {
		return func() {}, nil
	}
	lock, err := paths.Acquire(home, lockWait)
	if err != nil {
		return nil, err
	}
	return func() { _ = lock.Release() }, nil
}

func newTransaction(home string, dryRun bool) *transaction {
	written, err := loadWritten(home)
	if err != nil {
		// Unreadable history of our own writes: treat the record as empty rather
		// than refusing every write, but say so on stderr-turned-warning path is
		// unavailable here, so keep it silent and conservative (no ownership
		// check) — a corrupt record must not block a run that still has the
		// plan-level hash.
		written = &writtenState{Version: writtenStateVersion, Files: map[string]string{}}
	}
	return &transaction{home: home, dryRun: dryRun, pending: map[string][]byte{}, written: written}
}

// read returns the bytes a planner must see at path: the planned-but-unwritten
// content from earlier in this run when there is any, otherwise the file on disk.
// pendingUnder lists the files this run has staged under dir, keyed by their
// path relative to it. It is what makes a dry run's preview complete: the
// writer never touched those files, so a reader of the disk would miss them.
func (t *transaction) pendingUnder(dir string) map[string][]byte {
	prefix := filepath.Clean(dir) + string(filepath.Separator)
	out := map[string][]byte{}
	for path, raw := range t.pending {
		if strings.HasPrefix(filepath.Clean(path), prefix) {
			out[strings.TrimPrefix(filepath.Clean(path), prefix)] = raw
		}
	}
	return out
}

func (t *transaction) read(path string) ([]byte, error) {
	if content, ok := t.pending[path]; ok {
		return content, nil
	}
	return os.ReadFile(path)
}

// hasPending answers whether this transaction already planned a write to path.
// Apply uses it to distinguish an outside drift check (which must compare the
// report baseline) from a second proposal composing onto the first proposal's
// pending bytes in the same run.
func (t *transaction) hasPending(path string) bool {
	_, ok := t.pending[path]
	return ok
}

// stage records one intended write. It backs up the bytes it is about to replace
// (real runs only) and remembers the new content so the next planner sees it.
//
// A write whose content already matches what this run staged earlier is dropped:
// two skills that compile to the same companion file must not produce a second
// manifest row that would restore the first write's output on rollback.
func (t *transaction) stage(row txnFile, content []byte) (txnFile, error) {
	row.Seq = len(t.files) + 1
	row.HashTo = hashText(string(content))

	// What is on the disk right now, before this run's own pending writes are
	// taken into account: both locks below are about the world outside the run.
	disk, diskErr := os.ReadFile(row.Path)
	if row.detachPath != "" {
		// A link is not a previous version: there is nothing of ours to preserve,
		// nothing to back up, and no hand edit to protect.
		disk, diskErr = nil, os.ErrNotExist
	}
	onDisk := diskErr == nil

	previous, readErr := t.read(row.Path)
	exists := readErr == nil
	if exists {
		row.HashFrom = hashText(string(previous))
	}
	if exists && string(previous) == string(content) {
		row.Action = "skip"
		return row, nil
	}

	_, ours := t.pending[row.Path]
	if row.expectHash != "" && !ours && onDisk && hashText(string(disk)) != row.expectHash {
		// Two skills sharing one file are expected to differ from the disk; an
		// outside edit between planning and writing is not.
		row.Action = "refuse"
		return row, errTargetChanged{Path: row.Path}
	}
	if row.owned && !ours && onDisk && t.stale(row, disk) {
		// collider wrote this file before and the bytes are not what it left there, so
		// a whole-file overwrite would erase a hand edit.
		row.Action = "refuse"
		return row, errHandEdited{Path: row.Path}
	}

	if exists {
		row.Action = "update"
	} else {
		row.Action = "create"
	}
	if t.dryRun {
		t.pending[row.Path] = content
		t.files = append(t.files, row)
		return row, nil
	}
	if t.stamp == "" {
		t.stamp = manifestStamp(t.home)
	}
	if exists {
		backup := filepath.Join(t.home, "history", t.stamp, "files", fmt.Sprintf("%03d", row.Seq), filepath.Base(row.Path))
		if err := paths.WriteSecretFile(backup, previous); err != nil {
			return row, fmt.Errorf("backup %s: %w", backup, err)
		}
		row.Backup = backup
	}
	if row.detachPath != "" {
		if err := os.Remove(row.detachPath); err != nil && !os.IsNotExist(err) {
			return row, fmt.Errorf("detach %s: %w", row.detachPath, err)
		}
	}
	// The shadow capture runs before the write so the pre-mutation baseline
	// exists even for the first versioned mutation of this file.
	_ = rulever.Capture(t.home, row.Path)
	if err := paths.WriteFile(row.Path, content, fileMode(row.Mode)); err != nil {
		return row, fmt.Errorf("write %s: %w", row.Path, err)
	}
	t.pending[row.Path] = content
	t.files = append(t.files, row)
	return row, nil
}

// fileMode turns the manifest's numeric mode into a permission set, defaulting to
// 0600: every write this tool makes is readable only by its owner unless the skill
// itself declared otherwise.
func fileMode(mode uint32) os.FileMode {
	if mode == 0 {
		return 0o600
	}
	return os.FileMode(mode).Perm()
}

// commit writes the manifest that makes the run reversible. A dry run has nothing
// to commit: it also has no stamp, because allocating one would create a history
// directory for a run that changed nothing.
// stale reports whether a whole-file target moved since collider last wrote it. A path
// collider has never written has nothing to compare against, so it is not stale.
func (t *transaction) stale(row txnFile, current []byte) bool {
	if t.written == nil {
		return false
	}
	last, ok := t.written.Files[row.Path]
	if !ok || last == "" {
		return false
	}
	return hashText(string(current)) != last
}

func (t *transaction) commit() error {
	if t.dryRun || len(t.files) == 0 {
		return nil
	}
	if t.stamp == "" {
		return nil
	}
	manifest := installManifest{Stamp: t.stamp, At: nowStamp(), Files: t.files}
	raw, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	if err := paths.WriteSecretFile(filepath.Join(t.home, "history", t.stamp, "manifest.json"), raw); err != nil {
		return err
	}
	// The record follows the manifest: a run that cannot say what it wrote must
	// not later refuse to touch the files it did write.
	if t.written != nil {
		t.written.record(t.files)
		if err := t.written.save(t.home); err != nil {
			return err
		}
	}
	// Version every file the transaction wrote. One commit per file is noisier
	// than one commit per stamp, but the shadow history must reflect each
	// file's own evolution — and failure here is loud, never blocking: the
	// manifest already made the run reversible.
	for _, row := range t.files {
		if verr := rulever.Record(t.home, row.Path, "apply", ""); verr != nil {
			fmt.Fprintf(os.Stderr, "  warn: rulever: %v\n", verr)
		}
	}
	return nil
}

// readManifest loads one stamp's manifest. A stamp without one is not a run this
// binary can replay: guessing from the directory layout is how rollback used to
// restore the wrong half of a run.
func readManifest(home, stamp string) (installManifest, error) {
	path := filepath.Join(home, "history", stamp, "manifest.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		return installManifest{}, err
	}
	var manifest installManifest
	if err := json.Unmarshal(raw, &manifest); err != nil {
		return installManifest{}, fmt.Errorf("%s: %w", path, err)
	}
	return manifest, nil
}

// find returns the row that wrote a skill's canonical file.
func (m installManifest) find(skill, target string) (txnFile, bool) {
	for _, file := range m.Files {
		if file.Skill == skill && file.Target == target {
			return file, true
		}
	}
	return txnFile{}, false
}

// errTargetChanged reports a file that moved between planning and writing.
type errTargetChanged struct{ Path string }

func (e errTargetChanged) Error() string {
	return e.Path + " changed after it was planned; re-run the command so the plan sees the current bytes"
}

// errHandEdited reports a target that collider once wrote and someone has since changed.
type errHandEdited struct{ Path string }

func (e errHandEdited) Error() string {
	return e.Path + " was edited by hand since collider last wrote it; merge the change by hand or delete the file to let collider rebuild it"
}
