// Package ledger remembers what the human already decided about a proposal so
// the same collision is not proposed again every patrol.
//
// `collider apply` already writes state/review.jsonl; nothing read it back, which made
// `skip` and `ignore` decorative: the next run re-proposed the same rule and the
// reviewer paid the same attention twice. The two verbs mean different things and
// expire differently — `ignored` is a standing decision, `skipped` is a cooldown.
package ledger

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Actions as they appear in state/review.jsonl and in `collider ignore`.
const (
	ActionAccepted = "accepted"
	ActionSkipped  = "skipped"
	ActionIgnored  = "ignored"
)

// Scopes a decision can cover. An empty scope is a global decision, which is what
// every ledger written before the review screen offered a choice contains.
const (
	ScopeGlobal  = "global"
	ScopeProject = "project"
)

// UntilUpstreamChange is the only expiry a decision can carry: the ignore lasts
// until the upstream body the skill was derived from is rewritten. A calendar
// expiry was rejected — the reviewer either wants the rule gone or wants to hear
// about it when the upstream moves, and a date cannot know which.
const UntilUpstreamChange = "upstream_change"

// DefaultCooldown is how long a `skip` suppresses a proposal. Two weeks is long
// enough that the reviewer stops re-reading it, short enough that a real change
// in the upstream still surfaces.
const DefaultCooldown = 14 * 24 * time.Hour

// ValidCategories is the closed vocabulary of rejection categories, borrowed
// from backpass. A free-text reason says why in the reviewer's words; the
// category says it in a shape statistics can aggregate, which is how "what does
// this user keep rejecting" becomes answerable.
var ValidCategories = map[string]bool{
	"wrong-evidence":  true,
	"already-covered": true,
	"too-narrow":      true,
	"too-broad":       true,
	"disagree":        true,
}

// NormalizeCategory validates one category. An empty answer is allowed — a
// decision without a category is still a decision — but a misspelled one is
// refused, because the whole point of a closed vocabulary is that typos cannot
// silently fragment it.
func NormalizeCategory(raw string) (string, error) {
	category := strings.ToLower(strings.TrimSpace(raw))
	if category == "" {
		return "", nil
	}
	if !ValidCategories[category] {
		return "", fmt.Errorf("unknown category %q; valid: wrong-evidence, already-covered, too-narrow, too-broad, disagree", raw)
	}
	return category, nil
}

// Entry is one recorded decision.
type Entry struct {
	At            string `json:"at"`
	CollisionID   string `json:"collision_id,omitempty"`
	Skill         string `json:"skill"`
	CollisionType string `json:"collision_type"`
	Action        string `json:"action"`
	Reason        string `json:"reason,omitempty"`
	// Scope and Project narrow the decision. Empty scope means global; Project is
	// only meaningful with Scope == ScopeProject.
	Scope   string `json:"scope,omitempty"`
	Project string `json:"project,omitempty"`
	// Until is "" for a permanent decision. UpstreamHash is the fingerprint of the
	// upstream body at the moment the decision was recorded, which is what
	// UntilUpstreamChange compares against.
	Until        string `json:"until,omitempty"`
	UpstreamHash string `json:"upstream_hash,omitempty"`
	// Category is the closed-vocabulary rejection class (wrong-evidence,
	// already-covered, …) when the reviewer named one. Reason stays the
	// free-text half.
	Category string `json:"category,omitempty"`
}

// Identity is the collision a decision is about: a skill, a collision type, and
// the scope the decision covers. The scope is part of the identity because
// "ignore this here" and "ignore this everywhere" are different decisions that
// must be able to coexist for one skill.
type Identity struct {
	Skill         string
	CollisionType string
	Scope         string
	Project       string
}

// For builds the identity of a proposal: a collision that arrived without a
// project can only ever be covered by a global decision.
func For(skillName, collisionType, project string) Identity {
	id := Identity{Skill: skillName, CollisionType: collisionType, Scope: ScopeGlobal}
	if strings.TrimSpace(project) != "" {
		id.Scope = ScopeProject
		id.Project = project
	}
	return id
}

func (i Identity) normalized() Identity {
	out := Identity{
		Skill:         strings.ToLower(strings.TrimSpace(i.Skill)),
		CollisionType: strings.ToLower(strings.TrimSpace(i.CollisionType)),
		Scope:         strings.ToLower(strings.TrimSpace(i.Scope)),
		Project:       strings.TrimSpace(i.Project),
	}
	if out.Scope != ScopeProject {
		out.Scope = ScopeGlobal
		// A global decision covers every project, so keeping one in the field would
		// list the same decision twice per project it was made from.
		out.Project = ""
	}
	return out
}

// Key is what a decision is stored under. The project is kept verbatim: it is a
// path fragment and two directories that differ only by case are two projects.
func (i Identity) Key() string {
	n := i.normalized()
	key := n.Skill + ":" + n.CollisionType
	if n.Scope == ScopeProject {
		key += "@" + ScopeProject + ":" + n.Project
	}
	return key
}

// covers reports whether a decision recorded for `entry` suppresses a proposal of
// `proposal`. A global decision covers every project; a project decision covers
// only its own, so muting a rule in one repo never hides it in another.
func covers(entry, proposal Identity) bool {
	if entry.Skill != proposal.Skill || entry.CollisionType != proposal.CollisionType {
		return false
	}
	if entry.Scope == ScopeGlobal {
		return true
	}
	return entry.Scope == proposal.Scope && entry.Project == proposal.Project
}

// FilePath is where decisions live.
func FilePath(home string) string {
	return filepath.Join(home, "state", "review.jsonl")
}

// Key is the identity a decision applies to. The collision id is per report and
// meaningless next week, so suppression keys on skill and collision type.
func Key(skillName, collisionType string) string {
	return strings.ToLower(strings.TrimSpace(skillName)) + ":" + strings.ToLower(strings.TrimSpace(collisionType))
}

// Store is a loaded ledger.
type Store struct {
	path    string
	entries []Entry
}

// Load reads the ledger. A missing file is an empty ledger; a corrupt line is an
// error, because silently forgetting an `ignore` re-proposes what the reviewer
// already rejected.
func Load(home string) (*Store, error) {
	store := &Store{path: FilePath(home)}
	file, err := os.Open(store.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return store, nil
		}
		return nil, fmt.Errorf("open review ledger: %w", err)
	}
	defer file.Close()

	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 64*1024), 1<<20)
	line := 0
	for scanner.Scan() {
		line++
		raw := strings.TrimSpace(scanner.Text())
		if raw == "" {
			continue
		}
		var entry Entry
		if err := json.Unmarshal([]byte(raw), &entry); err != nil {
			return nil, fmt.Errorf("%s line %d: %w", store.path, line, err)
		}
		store.entries = append(store.entries, entry)
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("read review ledger: %w", err)
	}
	return store, nil
}

// Len reports how many decisions are remembered.
func (s *Store) Len() int {
	if s == nil {
		return 0
	}
	return len(s.entries)
}

// Entries returns the decisions oldest first.
func (s *Store) Entries() []Entry {
	if s == nil {
		return nil
	}
	return append([]Entry(nil), s.entries...)
}

// Suppressed reports whether a proposal should be held back, and why. The newest
// decision that covers the proposal wins, so a project-scoped acceptance lifts a
// global ignore for that project only.
//
// upstreamHash is the fingerprint of the upstream body the patch was derived from;
// an entry recorded with UntilUpstreamChange stops suppressing the moment the
// fingerprint no longer matches, which is how "remind me when upstream rewrites
// this" expires without a calendar.
//
// An expired decision speaks only for itself: a cooldown that ran out, or an
// ignore whose upstream moved, is not an answer for the whole ledger. The scan
// keeps going, because a permanent global ignore recorded earlier still stands.
func (s *Store) Suppressed(proposal Identity, upstreamHash string, now time.Time, cooldown time.Duration) (bool, string) {
	if s == nil {
		return false, ""
	}
	normalized := proposal.normalized()
	// Newest wins, so `collider ignore --remove` (which appends an accept) takes effect
	// without rewriting history.
	for index := len(s.entries) - 1; index >= 0; index-- {
		entry := s.entries[index]
		decision := Identity{Skill: entry.Skill, CollisionType: entry.CollisionType, Scope: entry.Scope, Project: entry.Project}.normalized()
		if !covers(decision, normalized) {
			continue
		}
		where := ""
		// A global decision is spelled out: once project decisions exist, a bare
		// "ignored" reads as "ignored here", which is the wrong promise.
		scopeWord := " globally"
		if decision.Scope == ScopeProject {
			where = " in " + decision.Project
			scopeWord = where
		}
		switch entry.Action {
		case ActionIgnored:
			if entry.Until == UntilUpstreamChange {
				if entry.UpstreamHash == "" || upstreamHash == "" || entry.UpstreamHash != upstreamHash {
					// The upstream moved, or we cannot prove it did not. Either way the
					// reviewer asked to be told, and staying silent would be the answer
					// they did not choose. This decision has nothing left to say, but an
					// older permanent ignore still does.
					continue
				}
				return true, "ignored" + scopeWord + " until the upstream changes" + reasonSuffix(entry)
			}
			return true, "ignored" + scopeWord + reasonSuffix(entry)
		case ActionSkipped:
			when, err := time.Parse(time.RFC3339, entry.At)
			if err != nil {
				// An unparsable timestamp must not become a permanent mute. Like an
				// expired cooldown, it does not speak for older decisions either.
				continue
			}
			if now.Sub(when) < cooldown {
				return true, fmt.Sprintf("skipped %s ago%s%s", humanDuration(now.Sub(when)), where, reasonSuffix(entry))
			}
			continue
		default:
			return false, ""
		}
	}
	return false, ""
}

// Append adds a decision and writes it. The file is append-only: the newest
// entry for an identity is the decision in force.
func (s *Store) Append(entry Entry) error {
	if entry.At == "" {
		entry.At = time.Now().UTC().Format(time.RFC3339)
	}
	entry.Skill = strings.TrimSpace(entry.Skill)
	entry.CollisionType = strings.TrimSpace(entry.CollisionType)
	entry.Scope = strings.ToLower(strings.TrimSpace(entry.Scope))
	if entry.Scope == "" {
		entry.Scope = ScopeGlobal
	}
	entry.Project = strings.TrimSpace(entry.Project)
	if entry.Skill == "" || entry.CollisionType == "" {
		return errors.New("a decision needs both a skill and a collision type")
	}
	switch entry.Scope {
	case ScopeGlobal:
		// A global decision with a project left on it would print the project in
		// `collider ignore --list` while covering every project.
		entry.Project = ""
	case ScopeProject:
		if entry.Project == "" {
			return errors.New("a project-scoped decision needs a project")
		}
	default:
		return fmt.Errorf("unknown scope %q (want global or project)", entry.Scope)
	}
	if entry.Until != "" && entry.Until != UntilUpstreamChange {
		return fmt.Errorf("unknown expiry %q (want %s)", entry.Until, UntilUpstreamChange)
	}
	switch entry.Action {
	case ActionAccepted, ActionSkipped, ActionIgnored:
	default:
		return fmt.Errorf("unknown action %q", entry.Action)
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return fmt.Errorf("create state dir: %w", err)
	}
	raw, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	file, err := os.OpenFile(s.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("open review ledger: %w", err)
	}
	defer file.Close()
	if _, err := file.Write(append(raw, '\n')); err != nil {
		return fmt.Errorf("write review ledger: %w", err)
	}
	s.entries = append(s.entries, entry)
	return nil
}

// Ignore records a standing "never propose this again" at the given scope. An
// entry with Until == UntilUpstreamChange re-opens when the upstream body moves.
func (s *Store) Ignore(proposal Identity, reason, category, until, upstreamHash string) error {
	normalizedCategory, err := NormalizeCategory(category)
	if err != nil {
		return err
	}
	category = normalizedCategory
	if until == UntilUpstreamChange && upstreamHash == "" {
		// Without a fingerprint the entry would re-open on the next run, so the
		// reviewer would be told the decision was recorded and then see the same
		// proposal again. Refusing is the honest answer.
		return errors.New("cannot ignore until the upstream changes without an upstream fingerprint")
	}
	if until != UntilUpstreamChange {
		upstreamHash = ""
	}
	return s.Append(Entry{
		Skill:         proposal.Skill,
		CollisionType: proposal.CollisionType,
		Scope:         proposal.Scope,
		Project:       proposal.Project,
		Until:         until,
		UpstreamHash:  upstreamHash,
		Action:        ActionIgnored,
		Reason:        reason,
		Category:      category,
	})
}

// Lift cancels an ignore or cooldown by recording an acceptance at the same
// scope, which is the newest decision covering that scope.
func (s *Store) Lift(proposal Identity) error {
	return s.Append(Entry{
		Skill:         proposal.Skill,
		CollisionType: proposal.CollisionType,
		Scope:         proposal.Scope,
		Project:       proposal.Project,
		Action:        ActionAccepted,
		Reason:        "ignore lifted",
	})
}

// Standing returns one row per identity with the decision in force, sorted by
// skill, then type, then scope, for `collider ignore list`.
func (s *Store) Standing() []Entry {
	if s == nil {
		return nil
	}
	latest := map[string]Entry{}
	for _, entry := range s.entries {
		identity := Identity{Skill: entry.Skill, CollisionType: entry.CollisionType, Scope: entry.Scope, Project: entry.Project}
		latest[identity.Key()] = entry
	}
	rows := make([]Entry, 0, len(latest))
	for _, entry := range latest {
		rows = append(rows, entry)
	}
	rank := func(scope string) int {
		if strings.EqualFold(scope, ScopeProject) {
			return 1
		}
		return 0
	}
	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].Skill != rows[j].Skill {
			return rows[i].Skill < rows[j].Skill
		}
		if rows[i].CollisionType != rows[j].CollisionType {
			return rows[i].CollisionType < rows[j].CollisionType
		}
		if rank(rows[i].Scope) != rank(rows[j].Scope) {
			return rank(rows[i].Scope) < rank(rows[j].Scope)
		}
		return rows[i].Project < rows[j].Project
	})
	return rows
}

// InForce reports whether the standing decision for this identity currently
// suppresses proposals. upstreamHash is the fingerprint of the upstream body as
// it is *now*: comparing a row against the hash it was recorded with would always
// match and an upstream-expiring ignore would never re-open.
//
// An empty upstreamHash means the caller cannot prove the upstream is unchanged,
// so an upstream-expiring decision is reported as no longer in force — the same
// fail-open rule Suppressed applies.
func (s *Store) InForce(entry Entry, upstreamHash string, now time.Time, cooldown time.Duration) bool {
	identity := Identity{Skill: entry.Skill, CollisionType: entry.CollisionType, Scope: entry.Scope, Project: entry.Project}
	suppressed, _ := s.Suppressed(identity, upstreamHash, now, cooldown)
	return suppressed
}

func reasonSuffix(entry Entry) string {
	if entry.Reason == "" {
		return ""
	}
	return ": " + entry.Reason
}

func humanDuration(d time.Duration) string {
	switch {
	case d >= 24*time.Hour:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	case d >= time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	case d >= time.Minute:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	default:
		return "moments"
	}
}
