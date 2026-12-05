package upstream

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	"github.com/johnwangggg/memory-collider/internal/paths"
)

// Lockfile pins what was fetched, so `collider apply` can restore a known Base and
// `collider rollback` can be exact (设计规格 FR-1, D9).
type Lockfile struct {
	Version   string               `json:"version"`
	Upstreams map[string]LockEntry `json:"upstreams"`
}

// LockEntry is one upstream's pinned state.
type LockEntry struct {
	Type      string               `json:"type"`
	URL       string               `json:"url,omitempty"`
	Path      string               `json:"path,omitempty"`
	Ref       string               `json:"ref,omitempty"`
	Commit    string               `json:"commit,omitempty"`
	ETag      string               `json:"etag,omitempty"`
	FetchedAt string               `json:"fetched_at"`
	Skills    map[string]LockSkill `json:"skills"`
}

// LockSkill records a skill's file hashes so drift is detectable without a diff.
type LockSkill struct {
	Path string            `json:"path"`
	Hash map[string]string `json:"hash"`
}

// LoadLockfile returns an empty lockfile when the file does not exist yet.
func LoadLockfile(path string) (*Lockfile, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return &Lockfile{Version: "1", Upstreams: map[string]LockEntry{}}, nil
		}
		return nil, err
	}
	lock := &Lockfile{}
	if err := json.Unmarshal(raw, lock); err != nil {
		return nil, err
	}
	if lock.Upstreams == nil {
		lock.Upstreams = map[string]LockEntry{}
	}
	if lock.Version == "" {
		lock.Version = "1"
	}
	return lock, nil
}

// Save writes the lockfile 0600, creating the parent directory if needed.
func (l *Lockfile) Save(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(l, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	// Atomic: a half-written lockfile makes the next sync re-fetch every
	// upstream from scratch, which is the one state this file exists to avoid.
	return paths.WriteSecretFile(path, raw)
}

// Record pins one fetched upstream.
func (l *Lockfile) Record(fetched Fetched) {
	entry := LockEntry{
		Type:      fetched.Type,
		Commit:    fetched.Commit,
		ETag:      fetched.ETag,
		FetchedAt: time.Now().UTC().Format(time.RFC3339),
		Skills:    map[string]LockSkill{},
	}
	if entry.ETag == "" && !fetched.NotModified {
		if prior, ok := l.Upstreams[fetched.Name]; ok {
			entry.ETag = prior.ETag
		}
	}
	for _, skill := range fetched.Skills {
		entry.Skills[skill.Name] = LockSkill{Path: skill.Path, Hash: skill.Hashes()}
	}
	l.Upstreams[fetched.Name] = entry
}

// ETagOf returns the last-seen ETag for an upstream, empty when unknown.
func (l *Lockfile) ETagOf(name string) string {
	if entry, ok := l.Upstreams[name]; ok {
		return entry.ETag
	}
	return ""
}

// BaseDir is where a skill's Base snapshot lives: the upstream bytes as of the sync
// that established the baseline. It is written once and then left alone, so it means
// "what upstream looked like when this skill entered the catalog" rather than "what
// upstream said five minutes ago".
func BaseDir(home, upstreamName, skillName string) string {
	return filepath.Join(home, "cache", "bases", upstreamName, skillName)
}

// FetchedDir is where the most recent fetch of a skill is kept, rewritten on every
// sync. Stage 2 needs both sides: without a separate Upstream snapshot the Base
// snapshot is overwritten each sync and upstream_upgrade can never be distinguished
// from missing_guardrail — the four-input engine silently degrades to three.
func FetchedDir(home, upstreamName, skillName string) string {
	return filepath.Join(home, "cache", "fetched", upstreamName, skillName)
}

// PruneBases deletes base and fetched snapshots of skills the upstream no longer
// publishes. Without it a deleted skill keeps a Base directory on disk, so
// `collider collide` keeps colliding against a rule the upstream already removed — the
// snapshot would outlive the thing it snapshots.
func PruneBases(home string, fetched Fetched) ([]string, error) {
	keep := make(map[string]bool, len(fetched.Skills))
	for _, skill := range fetched.Skills {
		keep[skill.Name] = true
	}
	var removed []string
	for _, kind := range []string{"bases", "fetched"} {
		gone, err := pruneKind(filepath.Join(home, "cache", kind, fetched.Name), keep)
		removed = append(removed, gone...)
		if err != nil {
			return removed, err
		}
	}
	return removed, nil
}

// pruneKind removes every directory under root whose name is not in keep.
func pruneKind(root string, keep map[string]bool) ([]string, error) {
	entries, err := os.ReadDir(root)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var removed []string
	for _, entry := range entries {
		if !entry.IsDir() || keep[entry.Name()] {
			continue
		}
		if err := os.RemoveAll(filepath.Join(root, entry.Name())); err != nil {
			return removed, err
		}
		removed = append(removed, entry.Name())
	}
	return removed, nil
}

// SnapshotFetched rewrites the Upstream snapshot with the bytes just fetched. Every
// sync overwrites it: it is the "latest upstream" half of the four inputs.
func SnapshotFetched(home string, fetched Fetched, skill Skill) error {
	return writeSnapshot(FetchedDir(home, fetched.Name, skill.Name), fetched, skill)
}

// SnapshotBase writes the Base snapshot only if it does not exist yet. A skill's
// baseline is set by the first sync that carries it and is not moved by later ones:
// if it were, an upstream rewrite would silently become "what the user already had",
// every difference the reviewer was meant to see would vanish, and an ignore recorded
// against the old baseline would never re-open. Promotion is a separate, explicit act
// (see `adopt`/`apply`), never a side effect of fetching.
func SnapshotBase(home string, fetched Fetched, skill Skill) error {
	dst := BaseDir(home, fetched.Name, skill.Name)
	if _, err := os.Stat(filepath.Join(dst, SkillFileName)); err == nil {
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}
	return writeSnapshot(dst, fetched, skill)
}

// writeSnapshot materializes one skill directory from the fetch, replacing whatever
// was there so a check that replaces a directory cannot land on top of removed files.
func writeSnapshot(dst string, fetched Fetched, skill Skill) error {
	src := filepath.Join(fetched.Root, filepath.FromSlash(skill.Path))
	if err := os.RemoveAll(dst); err != nil {
		return err
	}
	if len(skill.Content) > 0 {
		for rel, body := range skill.Content {
			to := filepath.Join(dst, filepath.FromSlash(rel))
			if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
				return err
			}
			if err := paths.WriteSecretFile(to, []byte(body)); err != nil {
				return err
			}
		}
		return nil
	}
	for rel := range skill.Files {
		from := filepath.Join(src, filepath.FromSlash(rel))
		to := filepath.Join(dst, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
			return err
		}
		raw, err := os.ReadFile(from)
		if err != nil {
			return err
		}
		if err := paths.WriteSecretFile(to, raw); err != nil {
			return err
		}
	}
	return nil
}
