package upstream

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"

	"github.com/johnwangggg/memory-collider/internal/config"
	"github.com/johnwangggg/memory-collider/internal/paths"
	"github.com/johnwangggg/memory-collider/internal/skill"
)

// Result is one upstream's sync outcome. Quarantined names the skills excluded
// from the materialized cache by blocking security findings: they are reported
// on every sync but never reach disk.
type Result struct {
	Fetched     Fetched
	Alerts      []Alert
	Quarantined []string
	Error       error
}

// Sync materializes every configured upstream into the cache, pins it in the
// lockfile, snapshots each skill's Base bytes and scans the content.
// A fetch error is recorded per upstream instead of aborting the whole run, so
// one dead subscription cannot hide the others.
//
// Fetches run concurrently (设计规格: "collider sync（10 个上游并发）≤ 5s"), but the
// lockfile is written once, in config order, so two runs of the same config always
// produce the same file. Nothing touches the lockfile before every worker is done.
func Sync(cfg *config.Config, home string, only string) ([]Result, *Lockfile, error) {
	cacheRoot := filepath.Join(home, "cache", "upstreams")
	if err := os.MkdirAll(cacheRoot, 0o700); err != nil {
		return nil, nil, err
	}
	lockPath := paths.LockfileFile(home)
	lock, err := LoadLockfile(lockPath)
	if err != nil {
		return nil, nil, fmt.Errorf("%s: %w", lockPath, err)
	}

	selected := make([]config.Upstream, 0, len(cfg.Upstreams))
	for _, up := range cfg.Upstreams {
		if only != "" && up.Name != only {
			continue
		}
		selected = append(selected, up)
	}

	fetched := make([]Fetched, len(selected))
	errs := make([]error, len(selected))
	var wg sync.WaitGroup
	for index, up := range selected {
		wg.Add(1)
		go func(index int, up config.Upstream) {
			defer wg.Done()
			switch up.Type {
			case "git":
				fetched[index], errs[index] = syncGit(up, cacheRoot)
			case "local_dir":
				fetched[index], errs[index] = syncLocalDir(up)
			case "raw_url":
				fetched[index], errs[index] = syncRawURL(up, cacheRoot, lock.ETagOf(up.Name))
			case "okf":
				fetched[index], errs[index] = syncOKF(up)
			default:
				errs[index] = fmt.Errorf("unknown upstream type %q", up.Type)
			}
		}(index, up)
	}
	wg.Wait()

	// Scan, snapshot and pin serially: this is local work on a lockfile that has no
	// safe concurrent writer, and it is dominated by the fetch that just finished.
	results := make([]Result, 0, len(selected))
	for index, up := range selected {
		res := Result{Fetched: fetched[index], Error: errs[index]}
		if res.Error == nil {
			res.Alerts, res.Error = ScanSkills(res.Fetched, up.Security)
		}
		if res.Error == nil {
			// Quarantine is per skill, not per upstream: one poisoned skill must not
			// strip the subscription of its clean skills. Quarantined skills are
			// excluded from everything downstream — snapshots, bases, pruning view
			// and the lockfile — because cache/bases is read by `collider collide` and
			// `collider patrol --no-sync` without re-scanning. Their absence from the
			// pruning view also drops any older baseline bytes, so a skill that
			// turns poisonous loses its foothold instead of keeping yesterday's.
			bad := QuarantinedSkills(res.Alerts)
			if len(bad) > 0 {
				kept := make([]Skill, 0, len(res.Fetched.Skills))
				for _, sk := range res.Fetched.Skills {
					if bad[sk.Name] {
						res.Quarantined = append(res.Quarantined, sk.Name)
						continue
					}
					kept = append(kept, sk)
				}
				res.Fetched.Skills = kept
			}
		}
		if res.Error == nil {
			for _, skill := range res.Fetched.Skills {
				// Upstream first: the Base write copies nothing and reads nothing, it
				// only decides whether this skill already has a baseline.
				if err := SnapshotFetched(home, res.Fetched, skill); err != nil {
					res.Error = err
					break
				}
				if err := SnapshotBase(home, res.Fetched, skill); err != nil {
					res.Error = err
					break
				}
			}
		}
		if res.Error == nil {
			// Drop snapshots for skills that vanished upstream, then pin what is left.
			_, res.Error = PruneBases(home, res.Fetched)
		}
		if res.Error == nil {
			lock.Record(res.Fetched)
		}
		results = append(results, res)
	}
	if err := lock.Save(lockPath); err != nil {
		return results, lock, err
	}
	return results, lock, nil
}

// normalizePaths makes configured paths usable as sparse-checkout patterns. Users
// write "./skills/" from shell habit; git's no-cone mode matches neither the "./"
// prefix nor a trailing slash, so a raw value silently checks out nothing.
func normalizePaths(paths []string) []string {
	out := make([]string, 0, len(paths))
	for _, path := range paths {
		clean := filepath.ToSlash(filepath.Clean(path))
		clean = strings.TrimPrefix(clean, "./")
		clean = strings.TrimSuffix(clean, "/")
		if clean == "" || clean == "." || clean == ".." || strings.HasPrefix(clean, "../") || strings.HasPrefix(clean, "/") {
			continue
		}
		out = append(out, clean)
	}
	return out
}

// syncGit keeps a shallow, sparse checkout per upstream and reports the resolved commit.
func syncGit(up config.Upstream, cacheRoot string) (Fetched, error) {
	if _, err := exec.LookPath("git"); err != nil {
		return Fetched{}, fmt.Errorf("git is required for git upstreams: %w", err)
	}
	dir := filepath.Join(cacheRoot, up.Name)
	branch := up.Ref
	if branch == "" {
		branch = "main"
	}

	if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
		if err := runGit("", "clone", "--depth", "1", "--filter=blob:none", "--no-checkout", "--branch", branch, up.URL, dir); err != nil {
			// A tag or a bare commit cannot use --branch; fetch it shallow by name.
			if cloneErr := runGit("", "clone", "--depth", "1", "--filter=blob:none", "--no-checkout", up.URL, dir); cloneErr != nil {
				return Fetched{}, cloneErr
			}
			if fetchErr := runGit(dir, "fetch", "--depth", "1", "origin", branch); fetchErr != nil {
				return Fetched{}, fetchErr
			}
			if checkoutErr := runGit(dir, "checkout", "--detach", "FETCH_HEAD"); checkoutErr != nil {
				return Fetched{}, checkoutErr
			}
		}
	} else {
		if err := runGit(dir, "fetch", "--depth", "1", "origin", branch); err != nil {
			return Fetched{}, err
		}
		if err := runGit(dir, "checkout", "--detach", "FETCH_HEAD"); err != nil {
			return Fetched{}, err
		}
	}

	paths := normalizePaths(up.Paths)
	if len(paths) > 0 {
		if err := runGit(dir, append([]string{"sparse-checkout", "set", "--no-cone"}, paths...)...); err != nil {
			return Fetched{}, err
		}
	}
	if err := runGit(dir, "checkout"); err != nil {
		return Fetched{}, err
	}

	commitOut, err := exec.Command("git", "-C", dir, "rev-parse", "HEAD").Output()
	if err != nil {
		return Fetched{}, fmt.Errorf("rev-parse HEAD: %w", err)
	}

	if len(paths) == 0 {
		paths = []string{"."}
	}
	skills, err := collectSkills(dir, paths)
	if err != nil {
		return Fetched{}, err
	}
	return Fetched{Name: up.Name, Type: up.Type, Commit: strings.TrimSpace(string(commitOut)), Root: dir, Skills: skills}, nil
}

func syncLocalDir(up config.Upstream) (Fetched, error) {
	root := config.ExpandPath(up.Path)
	info, err := os.Stat(root)
	if err != nil {
		return Fetched{}, err
	}
	if !info.IsDir() {
		return Fetched{}, fmt.Errorf("%s is not a directory", root)
	}
	paths := up.Paths
	if len(paths) == 0 {
		paths = []string{"."}
	}
	skills, err := collectSkills(root, paths)
	if err != nil {
		return Fetched{}, err
	}
	skills, ignored, err := filterByTags(root, skills, up.Tags)
	if err != nil {
		return Fetched{}, err
	}
	return Fetched{Name: up.Name, Type: up.Type, Root: root, Skills: skills, Ignored: ignored}, nil
}

// filterByTags drops skills whose frontmatter carries none of the wanted tags.
// An empty filter keeps everything: subscribing to a directory is a decision
// already, and only a `tags:` entry narrows it further.
func filterByTags(root string, skills []Skill, want []string) ([]Skill, []string, error) {
	if len(want) == 0 {
		return skills, nil, nil
	}
	wanted := make(map[string]bool, len(want))
	for _, tag := range want {
		wanted[strings.ToLower(strings.TrimSpace(tag))] = true
	}
	kept := make([]Skill, 0, len(skills))
	var dropped []string
	for _, entry := range skills {
		path := filepath.Join(root, filepath.FromSlash(entry.Path), SkillFileName)
		raw, err := os.ReadFile(path)
		if err != nil {
			return nil, nil, err
		}
		meta, _, err := skill.Parse(string(raw))
		if err != nil {
			return nil, nil, fmt.Errorf("%s: %w", entry.Path, err)
		}
		matched := false
		for _, tag := range meta.Tags {
			if wanted[strings.ToLower(strings.TrimSpace(tag))] {
				matched = true
				break
			}
		}
		if matched {
			kept = append(kept, entry)
			continue
		}
		dropped = append(dropped, fmt.Sprintf("%s: no tag in %v", entry.Path, want))
	}
	return kept, dropped, nil
}

// syncOKF reads an Open Knowledge Format knowledge pack (需求 6.1 item 4).
// Only its procedural notes become skills, and each note carries the one-hop
// references it links to, so a compiled skill is never a dangling citation.
func syncOKF(up config.Upstream) (Fetched, error) {
	root := config.ExpandPath(up.Path)
	skills, notes, err := LoadOKF(root, up.Paths)
	if err != nil {
		return Fetched{}, err
	}
	return Fetched{Name: up.Name, Type: up.Type, Root: root, Skills: skills, Ignored: notes}, nil
}

func runGit(dir string, args ...string) error {
	if dir != "" {
		args = append([]string{"-C", dir}, args...)
	}
	out, err := exec.Command("git", args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}
