package skill

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// AssetSet is the companion files beside one SKILL.md, keyed by slash path, with
// the mode each one must be written with.
//
// The mode is part of the identity of a companion file: a skill that ships
// scripts/check.sh and gets compiled with 0600 arrives non-executable, and the
// agent then reports "permission denied" as the skill's own failure. Carrying the
// mode through the plan is what makes the compiled copy usable.
type AssetSet map[string]Asset

// Asset is one companion file.
type Asset struct {
	Body string
	Mode os.FileMode
}

// LoadAssetSet reads every file beside SKILL.md in dir. Symlinks are skipped: a
// target must receive bytes, not a pointer back into the cache. Hidden
// directories are skipped so an editor's .git or .cache never ships.
func LoadAssetSet(dir string) AssetSet {
	assets := AssetSet{}
	_ = filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if entry.IsDir() {
			if entry.Name() != filepath.Base(dir) && strings.HasPrefix(entry.Name(), ".") {
				return fs.SkipDir
			}
			return nil
		}
		if entry.Type()&fs.ModeSymlink != 0 || !entry.Type().IsRegular() {
			return nil
		}
		rel, relErr := filepath.Rel(dir, path)
		if relErr != nil || rel == "SKILL.md" {
			return nil
		}
		info, infoErr := entry.Info()
		if infoErr != nil {
			return nil
		}
		raw, readErr := os.ReadFile(path)
		if readErr != nil {
			return nil
		}
		assets[filepath.ToSlash(rel)] = Asset{Body: string(raw), Mode: info.Mode().Perm()}
		return nil
	})
	if len(assets) == 0 {
		return nil
	}
	return assets
}

// LoadAssets is the content-only view of LoadAssetSet, kept for callers that only
// need bytes (export, diffing).
func LoadAssets(dir string) map[string]string {
	set := LoadAssetSet(dir)
	if set == nil {
		return nil
	}
	out := make(map[string]string, len(set))
	for rel, asset := range set {
		out[rel] = asset.Body
	}
	return out
}

// Bodies projects the set to bodies, which is what an exporter needs.
func (a AssetSet) Bodies() map[string]string {
	if len(a) == 0 {
		return nil
	}
	out := make(map[string]string, len(a))
	for rel, asset := range a {
		out[rel] = asset.Body
	}
	return out
}

// Merge overlays other on top of a: the local copy wins, because a hand-edited
// references/ file is the one the reviewer maintained.
func (a AssetSet) Merge(other AssetSet) AssetSet {
	if len(other) == 0 {
		return a
	}
	if a == nil {
		a = AssetSet{}
	}
	for rel, asset := range other {
		a[rel] = asset
	}
	return a
}

// DefaultAssetMode is what a companion file gets when nothing declared a mode:
// scripts are executable, everything else is readable.
func DefaultAssetMode(rel string) os.FileMode {
	lower := strings.ToLower(rel)
	if strings.HasSuffix(lower, ".sh") || strings.HasSuffix(lower, ".bash") ||
		strings.HasSuffix(lower, ".py") || strings.HasSuffix(lower, ".command") {
		return 0o755
	}
	return 0o644
}
