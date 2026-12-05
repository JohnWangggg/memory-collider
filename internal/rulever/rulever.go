// Package rulever versions every machine-made rule file mutation in a private
// shadow git repository. The shadow never touches the user's own repositories:
// it mirrors file content under ~/.memory-collider/rulestore and records one
// commit per operation, so what changed, when, and by which operation stays
// auditable forever. Two identities are deliberately separate: RuleHash (the
// measurement identity the audit ledger joins on) stays what it is, while the
// event log carries the lineage metadata (operation, target, hashes) that
// lets evidence timelines be compared against text evolution.
package rulever

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/johnwangggg/memory-collider/internal/paths"
)

// Event is one versioned mutation: which target file, which operation, and the
// rule text the operation acted on. Events are appended to events.jsonl inside
// the shadow worktree so metadata and content snapshot enter the same commit
// atomically.
type Event struct {
	TS       string `json:"ts"`
	Target   string `json:"target_id"`
	Op       string `json:"op"`
	RuleHash string `json:"rule_hash,omitempty"`
	RuleText string `json:"rule_text,omitempty"`
	FileHash string `json:"file_hash"`
	Commit   string `json:"git_commit,omitempty"`
}

// targetID keys the mirror directory. Absolute paths stay out of commit
// subjects; they live only in target.json inside the private shadow.
func targetID(absPath string) string {
	sum := sha256.Sum256([]byte(absPath))
	return hex.EncodeToString(sum[:])[:16]
}

func fileHash(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])[:16]
}

func storePath(home string) string {
	return filepath.Join(home, "rulestore")
}

// gitAvailable reports whether the shadow can be a real git repository. The
// fallback is content-addressed snapshots: same events, same mirrors, only the
// log/diff convenience is lost.
func gitAvailable() bool {
	_, err := exec.LookPath("git")
	return err == nil
}

func runGit(dir string, args ...string) error {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=memory-collider",
		"GIT_AUTHOR_EMAIL=collider@localhost",
		"GIT_COMMITTER_NAME=memory-collider",
		"GIT_COMMITTER_EMAIL=collider@localhost",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("git %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}

// ensureStore initializes the shadow repository on first contact.
func ensureStore(home string) (string, bool, error) {
	store := storePath(home)
	if err := os.MkdirAll(store, 0o700); err != nil {
		return "", false, err
	}
	isGit := gitAvailable()
	if isGit {
		if _, err := os.Stat(filepath.Join(store, ".git")); os.IsNotExist(err) {
			if err := runGit(store, "init", "-q"); err != nil {
				isGit = false
			}
		}
	}
	return store, isGit, nil
}

// mirror copies the target file's current content into the shadow worktree and
// writes target.json on first contact. It returns the file hash.
func mirror(store, absPath string, data []byte) (string, error) {
	id := targetID(absPath)
	dir := filepath.Join(store, "targets", id)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	meta := filepath.Join(dir, "target.json")
	if _, err := os.Stat(meta); os.IsNotExist(err) {
		payload, _ := json.Marshal(map[string]string{
			"target_id":  id,
			"path":       absPath,
			"first_seen": time.Now().UTC().Format(time.RFC3339),
		})
		if err := paths.WriteSecretFile(meta, payload); err != nil {
			return "", err
		}
	}
	name := filepath.Base(absPath)
	if err := paths.WriteSecretFile(filepath.Join(dir, name), data); err != nil {
		return "", err
	}
	return fileHash(data), nil
}

func appendEvent(store string, ev Event) error {
	line, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(store, "events.jsonl"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(append(line, '\n'))
	return err
}

func commit(store, op, target string) (string, error) {
	if err := runGit(store, "add", "-A"); err != nil {
		return "", err
	}
	// Nothing to commit is not an error: the same write can mirror identical
	// content twice (baseline capture followed by a no-op write).
	if err := runGit(store, "diff", "--cached", "--quiet"); err == nil {
		return "", nil
	}
	// The subject never carries the absolute path — the shadow is private, but
	// subjects are the likeliest thing to leak into a misplaced paste.
	subject := fmt.Sprintf("collider(%s): target %s", op, target)
	if err := runGit(store, "commit", "-q", "-m", subject, "-m", "Operation: "+op); err != nil {
		return "", err
	}
	cmd := exec.Command("git", "rev-parse", "HEAD")
	cmd.Dir = store
	out, err := cmd.Output()
	if err != nil {
		return "", nil
	}
	return strings.TrimSpace(string(out))[:12], nil
}

// snapshotFallback mirrors content into a content-addressed object store when
// git is unavailable. Events still record every mutation; only history
// navigation is lost.
func snapshotFallback(store string, data []byte, hash string) error {
	dir := filepath.Join(store, "objects")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return paths.WriteSecretFile(filepath.Join(dir, hash), data)
}

// record is the shared spine: mirror the file's current content, append the
// event, commit. Versioning failure is returned to the caller — it never
// silently passes, but callers decide whether a lifecycle operation should
// fail with it (the file and the ledger stay authoritative either way).
func record(home, absPath, op, ruleText string) error {
	data, err := os.ReadFile(absPath)
	if err != nil {
		return fmt.Errorf("rulever read target: %w", err)
	}
	store, isGit, err := ensureStore(home)
	if err != nil {
		return fmt.Errorf("rulever init: %w", err)
	}
	hash, err := mirror(store, absPath, data)
	if err != nil {
		return fmt.Errorf("rulever mirror: %w", err)
	}
	// Events go in before the commit so metadata and content snapshot enter the
	// same commit atomically. The event cannot carry its own commit hash —
	// that is knowable only after the commit exists — so the Commit field
	// stays empty and the correlation is by target+timestamp.
	ev := Event{
		TS:       time.Now().UTC().Format(time.RFC3339),
		Target:   targetID(absPath),
		Op:       op,
		RuleText: ruleText,
		FileHash: hash,
	}
	if err := appendEvent(store, ev); err != nil {
		return fmt.Errorf("rulever event: %w", err)
	}
	if isGit {
		if _, cerr := commit(store, op, targetID(absPath)); cerr != nil {
			return fmt.Errorf("rulever commit: %w", cerr)
		}
	} else if err := snapshotFallback(store, data, hash); err != nil {
		return fmt.Errorf("rulever snapshot: %w", err)
	}
	return nil
}

// Capture mirrors a target's pre-mutation state the first time the shadow sees
// it, so the very first recorded mutation already has a before/after pair.
// It is a no-op for targets the shadow already knows.
func Capture(home, absPath string) error {
	store, _, err := ensureStore(home)
	if err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(store, "targets", targetID(absPath), "target.json")); err == nil {
		return nil
	}
	return record(home, absPath, "baseline", "")
}

// Record versions one completed mutation of absPath. op is the lifecycle
// operation (adopt/promote/rollback/add/apply); ruleText is the rule the
// operation acted on, when there is one.
func Record(home, absPath, op, ruleText string) error {
	return record(home, absPath, op, ruleText)
}
