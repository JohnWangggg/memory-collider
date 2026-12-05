package contribute

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"

	"github.com/johnwangggg/memory-collider/internal/paths"
)

// Plan says where a contribution travels: which checkout carries the commit, in
// which directory the skill lives inside that repository, and which branch.
type Plan struct {
	Checkout string `json:"checkout"`
	// Subdir is the directory holding the skill inside the repository, so the
	// patch lands where the upstream keeps its skills rather than at the root.
	Subdir string `json:"subdir"`
	Branch string `json:"branch"`
	Base   string `json:"base"`
}

// PullRequest is one prepared `gh pr create` invocation.
//
// The generator never opens the request itself: a pull request is a public act
// against a repository the user may not own, so the exact command is printed for
// review and only run on `--open`.
type PullRequest struct {
	Slug   string   `json:"slug"`
	Branch string   `json:"branch"`
	Base   string   `json:"base"`
	Title  string   `json:"title"`
	Body   string   `json:"body"`
	Apply  []string `json:"apply"`
}

// CommandLine renders Apply as one copy-pasteable line.
func (p PullRequest) CommandLine() string {
	quoted := make([]string, 0, len(p.Apply))
	for _, arg := range p.Apply {
		quoted = append(quoted, shellQuote(arg))
	}
	return strings.Join(quoted, " ")
}

// shellQuote keeps a multi-line body safe to paste into a shell.
func shellQuote(text string) string {
	if text != "" && !strings.ContainsAny(text, " \t\n'\""+"$`\\&|<>*?;()[]{}!~#") {
		return text
	}
	return "'" + strings.ReplaceAll(text, "'", `'\''`) + "'"
}

// CheckCheckout is the first thing both Commit and Prepare ask, so a wrong path
// is reported as a wrong path instead of as a missing remote.
func CheckCheckout(dir string) error {
	if strings.TrimSpace(dir) == "" {
		return errors.New("no upstream checkout: pass --pr <path to the upstream clone>")
	}
	info, err := os.Stat(dir)
	if err != nil {
		return fmt.Errorf("%s is not a git checkout: %w", dir, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("%s is not a git checkout: not a directory", dir)
	}
	if _, err := gitLine(dir, "rev-parse", "--git-dir"); err != nil {
		return fmt.Errorf("%s is not a git checkout: %w", dir, err)
	}
	return nil
}

// Remote reads the repository slug and the default branch from a git checkout.
func Remote(dir string) (slug, defaultBranch string, err error) {
	remote, err := gitLine(dir, "remote", "get-url", "origin")
	if err != nil {
		return "", "", fmt.Errorf("%s has no origin remote: %w", dir, err)
	}
	slug = ParseSlug(remote)
	if slug == "" {
		return "", "", fmt.Errorf("cannot read owner/repo from the origin remote of %s (%q)", dir, remote)
	}
	// git knows the remote's default branch locally when the clone has a remote
	// HEAD, which is the answer that does not depend on gh being installed. gh
	// still covers a clone that never recorded one.
	if branch := remoteHead(dir); branch != "" {
		return slug, branch, nil
	}
	defaultBranch, err = ghLine(dir, "repo", "view", slug, "--json", "defaultBranchRef", "-q", ".defaultBranchRef.name")
	if err != nil || defaultBranch == "" {
		defaultBranch = "main"
	}
	return slug, defaultBranch, nil
}

// remoteHead reads the branch origin/HEAD points at, without a network call.
// The empty answer means the clone has no remote HEAD, not that the remote has no
// default branch.
func remoteHead(dir string) string {
	for _, args := range [][]string{
		{"symbolic-ref", "--short", "origin/HEAD"},
		{"rev-parse", "--abbrev-ref", "origin/HEAD"},
	} {
		ref, err := gitLine(dir, args...)
		if err != nil {
			continue
		}
		name := strings.TrimPrefix(strings.TrimSpace(ref), "origin/")
		if name != "" && name != "HEAD" {
			return name
		}
	}
	return ""
}

// ParseSlug turns any git remote URL into owner/repo. Both shapes a contributor
// actually has must work: `git@github.com:acme/skills.git` and
// `https://github.com/acme/skills.git`.
func ParseSlug(remote string) string {
	remote = strings.TrimSuffix(strings.TrimSpace(remote), "/")
	remote = strings.TrimSuffix(remote, ".git")
	// A local bare clone is a legitimate test and private-server remote. On
	// Windows it uses backslashes, and the drive colon must not be mistaken for
	// the scp syntax (git@host:owner/repo).
	remote = strings.ReplaceAll(remote, `\`, "/")
	if index := strings.Index(remote, "://"); index >= 0 {
		remote = remote[index+3:]
	}
	if at := strings.Index(remote, "@"); at >= 0 {
		remote = remote[at+1:]
	}
	drivePath := len(remote) >= 2 && (remote[0] >= 'a' && remote[0] <= 'z' || remote[0] >= 'A' && remote[0] <= 'Z') && remote[1] == ':'
	if colon := strings.Index(remote, ":"); !drivePath && colon >= 0 && !strings.Contains(remote[:colon], "/") {
		// The scp form keeps its path after a colon instead of a slash.
		remote = remote[colon+1:]
	}
	fields := strings.Split(remote, "/")
	if len(fields) < 2 {
		return ""
	}
	owner, repo := fields[len(fields)-2], fields[len(fields)-1]
	if owner == "" || repo == "" {
		return ""
	}
	return owner + "/" + repo
}

// Commit writes the patched skill onto its own branch in the checkout.
//
// The patch is written as the skill file itself, not as a .patch attachment: a
// maintainer reviews a rule in its own file, and a repository root full of diffs
// is not something they can merge.
func Commit(entry Entry, plan Plan) error {
	if !entry.Applicable {
		return fmt.Errorf("%s: the patch is a summary, not an applicable diff; a maintainer cannot merge it", entry.Dir)
	}
	if strings.TrimSpace(entry.Patched) == "" {
		return fmt.Errorf("%s: no patched body to commit", entry.Dir)
	}
	if plan.Branch == "" {
		plan.Branch = "memory-collider/" + entry.Dir
	}
	if err := CheckCheckout(plan.Checkout); err != nil {
		return err
	}

	if err := switchTo(plan); err != nil {
		return err
	}

	target := filepath.Join(plan.Checkout, filepath.FromSlash(path.Join(plan.Subdir, "SKILL.md")))
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	if err := paths.WriteFile(target, []byte(entry.Patched), 0o644); err != nil {
		return err
	}
	relative := filepath.Join(plan.Subdir, "SKILL.md")
	if err := runGit(plan.Checkout, "add", relative); err != nil {
		return err
	}
	return runGit(plan.Checkout, "-c", "user.name=Memory Collider", "-c", "user.email=memory-collider@localhost",
		"commit", "-q", "-m", PullTitle(entry), "-m", commitBody)
}

const commitBody = "Generated by Memory Collider from a locally verified collision.\n\nThe rule and the abstracted root cause travel with this commit; the session it\ncame from does not.\n"

// switchTo creates the branch when it does not exist yet and checks it out.
//
// A new contribution always starts from the base, never from whatever the user had
// checked out: branching from HEAD would silently carry an unrelated commit into a
// public pull request. A base that does not resolve is an error for the same
// reason — "we could not find main, so we used your work" is not a fallback.
//
// A dirty worktree is refused before any checkout: moving HEAD with local edits in
// place either loses them or drags them into the contribution, and both are the
// user's work to keep.
func switchTo(plan Plan) error {
	dirty, err := gitLine(plan.Checkout, "status", "--porcelain")
	if err != nil {
		return err
	}
	if dirty != "" {
		return fmt.Errorf("%s has uncommitted changes:\n%s\nCommit them, or keep them with `git stash push -u`, then run the command again. Memory Collider does not touch a worktree it did not create", plan.Checkout, dirty)
	}

	if _, err := gitLine(plan.Checkout, "rev-parse", "--verify", "refs/heads/"+plan.Branch); err == nil {
		return runGit(plan.Checkout, "checkout", "-q", plan.Branch)
	}
	base := plan.Base
	if base == "" {
		// The caller usually knows the base; this is for one that did not. A
		// repository whose default branch is not main would otherwise never find a
		// ref to branch from.
		base = remoteHead(plan.Checkout)
	}
	if base == "" {
		base = "main"
	}
	for _, ref := range []string{"refs/heads/" + base, "refs/remotes/origin/" + base} {
		if _, err := gitLine(plan.Checkout, "rev-parse", "--verify", ref); err != nil {
			continue
		}
		// The worktree is clean and the ref resolves, so the checkout alone puts the
		// branch on the base commit; a `reset --hard` here could only destroy work.
		return runGit(plan.Checkout, "checkout", "-q", "-B", plan.Branch, ref)
	}
	return fmt.Errorf("%s has no branch %q to contribute against; pass --base", plan.Checkout, base)
}

// Push publishes the contribution branch. `gh pr create --head` asks GitHub for a
// branch that exists on the remote, so a commit that never left the checkout
// produces "No commits between ...", a message that names neither the branch nor
// the missing push. The error here names both.
//
// The push belongs to opening the request, not to Commit: a user who only wants
// the printed command has not agreed to publish a branch yet.
func Push(dir, branch string) error {
	if err := runGit(dir, "push", "-u", "origin", branch); err != nil {
		return fmt.Errorf("branch %q is committed but was not pushed: %w\nThe pull request cannot be opened until it exists on origin; push it by hand with `git push -u origin %s`", branch, err, branch)
	}
	return nil
}

// Prepare turns an entry plus a prepared checkout into the `gh pr create` call.
func Prepare(entry Entry, plan Plan, bodyPath, title string) (PullRequest, error) {
	if !entry.Applicable {
		return PullRequest{}, fmt.Errorf("%s: the patch is a summary, not an applicable diff; a pull request must carry a patch a maintainer can apply", entry.Dir)
	}
	if err := CheckCheckout(plan.Checkout); err != nil {
		return PullRequest{}, err
	}
	slug, defaultBranch, err := Remote(plan.Checkout)
	if err != nil {
		return PullRequest{}, err
	}
	if plan.Base == "" {
		plan.Base = defaultBranch
	}
	if plan.Branch == "" {
		plan.Branch = "memory-collider/" + entry.Dir
	}
	if title == "" {
		title = PullTitle(entry)
	}
	apply := []string{
		"gh", "pr", "create",
		"--repo", slug,
		"--base", plan.Base,
		"--head", plan.Branch,
		"--title", title,
		"--body-file", bodyPath,
	}
	return PullRequest{Slug: slug, Branch: plan.Branch, Base: plan.Base, Title: title, Body: entry.Body, Apply: apply}, nil
}

// PullTitle is the first heading of the body, which already names the skill and
// the kind of change.
func PullTitle(entry Entry) string {
	for _, line := range strings.Split(entry.Body, "\n") {
		trimmed := strings.TrimSuffix(line, "\r")
		if heading := strings.TrimPrefix(trimmed, "## "); heading != trimmed && strings.TrimSpace(heading) != "" {
			return strings.TrimSpace(heading)
		}
	}
	return "Memory Collider: " + entry.Dir
}

// Open runs the prepared command and returns the URL gh printed.
func Open(dir string, request PullRequest) (string, error) {
	cmd := exec.Command(request.Apply[0], request.Apply[1:]...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	out, err := cmd.CombinedOutput()
	text := strings.TrimSpace(string(out))
	if err != nil {
		return "", fmt.Errorf("gh pr create: %w\n%s", err, text)
	}
	return text, nil
}

func runGit(dir string, args ...string) error {
	_, err := gitLine(dir, args...)
	return err
}

func gitLine(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return "", fmt.Errorf("git %s: %s", strings.Join(args, " "), strings.TrimSpace(string(exitErr.Stderr)))
		}
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

func ghLine(dir string, args ...string) (string, error) {
	cmd := exec.Command("gh", args...)
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return "", fmt.Errorf("gh %s: %s", strings.Join(args, " "), strings.TrimSpace(string(exitErr.Stderr)))
		}
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}
