// Package outcome tracks whether an applied guardrail actually worked.
//
// Without it a collision is fire-and-forget: the patch lands, the report is
// archived, and nobody learns that the same friction came back a week later.
// state/outcomes.jsonl records every applied collision; each later run asks
// whether that exact (skill, collision type) was verified again from threads
// younger than the patch. That answer is the only evidence that the guardrail
// earned its tokens.
package outcome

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

// FilePath is where applied collisions are recorded.
func FilePath(home string) string {
	return filepath.Join(home, "state", "outcomes.jsonl")
}

// Record is one applied guardrail.
type Record struct {
	At string `json:"at"`
	// Apply is the history stamp (`history/<stamp>/`) the patch was written
	// under, so a reader can find the manifest. At is RFC3339: a stamp is a
	// directory name and cannot be compared with a transcript timestamp.
	Apply         string   `json:"apply,omitempty"`
	Skill         string   `json:"skill"`
	CollisionType string   `json:"collision_type"`
	Confidence    float64  `json:"confidence"`
	Report        string   `json:"report,omitempty"`
	Upstream      string   `json:"upstream,omitempty"`
	BaseHash      string   `json:"base_hash,omitempty"`
	PatchedHash   string   `json:"patched_hash,omitempty"`
	TokensAfter   int      `json:"tokens_after,omitempty"`
	Targets       []string `json:"targets,omitempty"`
	// Scope is the scope the patch landed in ("global" or "project:<id>"). A
	// guardrail that holds globally but fails inside one repository is a different
	// fact from one that never worked anywhere.
	Scope string `json:"scope,omitempty"`
	// FrictionCategory is the Stage 1 label of the friction the patch answered.
	// Without it a recurrence can only say "it came back", not "it came back for
	// the same kind of reason", which is what a deeper diagnosis needs.
	FrictionCategory string `json:"friction_category,omitempty"`
	// EvidenceThreads is the set of threads the patch was derived from. Friction
	// in one of those threads is the original complaint, not a recurrence.
	EvidenceThreads []string `json:"evidence_threads,omitempty"`
}

// Recurrence is a later run finding the same friction again.
type Recurrence struct {
	Record
	// Threads are the evidence threads of the newer collision, newest first.
	Threads []string `json:"threads,omitempty"`
	// Days is how long after the patch the friction returned.
	Days int `json:"days"`
	// ObservedAt is when the run that saw the friction happened.
	ObservedAt string `json:"observed_at"`
	// Report is the run that observed it.
	// Report is the run that observed it, filled by the caller.
	Report string `json:"observed_in,omitempty"`
}

// Store is a loaded outcomes file.
type Store struct {
	path    string
	records []Record
}

// Load reads the outcomes file. A missing file is an empty store; a corrupt
// line is an error, because losing an outcome silently turns a failed guardrail
// into an untested one.
func Load(home string) (*Store, error) {
	store := &Store{path: FilePath(home)}
	file, err := os.Open(store.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return store, nil
		}
		return nil, fmt.Errorf("open outcomes: %w", err)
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
		var record Record
		if err := json.Unmarshal([]byte(raw), &record); err != nil {
			return nil, fmt.Errorf("%s line %d: %w", store.path, line, err)
		}
		store.records = append(store.records, record)
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("read outcomes: %w", err)
	}
	return store, nil
}

// Len reports how many guardrails were applied.
func (s *Store) Len() int {
	if s == nil {
		return 0
	}
	return len(s.records)
}

// Records returns the applied guardrails oldest first.
func (s *Store) Records() []Record {
	if s == nil {
		return nil
	}
	return append([]Record(nil), s.records...)
}

// Append records applied guardrails in one write.
func (s *Store) Append(records []Record) error {
	if len(records) == 0 {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return fmt.Errorf("create state dir: %w", err)
	}
	file, err := os.OpenFile(s.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("open outcomes: %w", err)
	}
	defer file.Close()
	now := time.Now().UTC().Format(time.RFC3339)
	for _, record := range records {
		if record.Skill == "" || record.CollisionType == "" {
			return errors.New("an outcome needs both a skill and a collision type")
		}
		if record.At == "" {
			record.At = now
		}
		raw, err := json.Marshal(record)
		if err != nil {
			return err
		}
		if _, err := file.Write(append(raw, '\n')); err != nil {
			return fmt.Errorf("write outcomes: %w", err)
		}
		s.records = append(s.records, record)
	}
	return nil
}

// Observed is one verified collision seen in a later run, as the caller
// describes it. Keeping this free of the collide package means the tracker can
// be tested against a transcript instead of a whole pipeline.
type Observed struct {
	Skill         string
	CollisionType string
	// Threads are the evidence threads, with the time the transcript puts on
	// each. A thread with no parseable timestamp is dropped by the caller.
	Threads map[string]time.Time
}

// Recurrences answers "which earlier guardrails failed to hold?".
//
// A candidate counts only when the gatekeeper already verified it: a model that
// hallucinates friction must not be able to mark a good guardrail as broken.
// Friction quoted from the threads the patch was derived from is the original
// complaint, not a recurrence, so those threads are excluded.
func (s *Store) Recurrences(observed []Observed, now time.Time) []Recurrence {
	if s == nil || len(s.records) == 0 {
		return nil
	}
	// The newest applied record per identity is the one in force: re-applying a
	// guardrail restarts the clock.
	newest := map[string]Record{}
	for _, record := range s.records {
		newest[key(record.Skill, record.CollisionType)] = record
	}
	out := make([]Recurrence, 0, len(observed))
	for _, item := range observed {
		record, ok := newest[key(item.Skill, item.CollisionType)]
		if !ok {
			continue
		}
		appliedAt, err := time.Parse(time.RFC3339, record.At)
		if err != nil {
			continue
		}
		original := map[string]bool{}
		for _, thread := range record.EvidenceThreads {
			original[thread] = true
		}
		threads := make([]string, 0, len(item.Threads))
		fresh := false
		for thread, at := range item.Threads {
			if thread == "" || original[thread] {
				continue
			}
			threads = append(threads, thread)
			// The date comes from the transcript, not from this run's clock, so a
			// backfilled import cannot look like a guardrail failing.
			if at.After(appliedAt) {
				fresh = true
			}
		}
		sort.Strings(threads)
		if !fresh {
			// Either the only evidence is the thread we already learned from, or it
			// is older than the patch: neither is the guardrail failing.
			continue
		}
		days := int(now.Sub(appliedAt).Hours() / 24)
		if days < 0 {
			days = 0
		}
		out = append(out, Recurrence{
			Record:     record,
			Threads:    threads,
			Days:       days,
			ObservedAt: now.UTC().Format(time.RFC3339),
		})
	}
	return out
}

// Summary aggregates the record set for `collider outcome`.
type Summary struct {
	Skill          string `json:"skill"`
	CollisionType  string `json:"collision_type"`
	Applied        int    `json:"applied"`
	LastApplied    string `json:"last_applied"`
	Recurrences    int    `json:"recurrences"`
	LastRecurrence string `json:"last_recurrence,omitempty"`
	// DaysSinceApply is 0 until a recurrence is seen.
	DaysSinceApply int `json:"days_since_apply,omitempty"`
}

// Summaries is the per-identity roll-up shown by `collider outcome list`.
func Summaries(records []Record, recurrences []Recurrence) []Summary {
	byKey := map[string]*Summary{}
	order := []string{}
	touch := func(record Record) *Summary {
		index := key(record.Skill, record.CollisionType)
		summary, ok := byKey[index]
		if !ok {
			summary = &Summary{Skill: record.Skill, CollisionType: record.CollisionType}
			byKey[index] = summary
			order = append(order, index)
		}
		return summary
	}
	for _, record := range records {
		summary := touch(record)
		summary.Applied++
		summary.LastApplied = record.At
	}
	for _, recurrence := range recurrences {
		summary := touch(recurrence.Record)
		summary.Recurrences++
		summary.LastRecurrence = recurrence.ObservedAt
		if summary.DaysSinceApply == 0 {
			summary.DaysSinceApply = recurrence.Days
		}
	}
	out := make([]Summary, 0, len(order))
	for _, index := range order {
		out = append(out, *byKey[index])
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Skill != out[j].Skill {
			return out[i].Skill < out[j].Skill
		}
		return out[i].CollisionType < out[j].CollisionType
	})
	return out
}

// ParseTime accepts the timestamp shapes the adapters and the model produce.
func ParseTime(raw string) time.Time {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}
	}
	for _, layout := range []string{time.RFC3339, time.RFC3339Nano, "2006-01-02T15:04:05", "2006-01-02 15:04:05", "2006-01-02"} {
		if parsed, err := time.Parse(layout, raw); err == nil {
			return parsed.UTC()
		}
	}
	return time.Time{}
}

func key(skill, collisionType string) string {
	return strings.ToLower(strings.TrimSpace(skill)) + ":" + strings.ToLower(strings.TrimSpace(collisionType))
}

// RecurrencePath is where observed recurrences are kept, so `collider outcome` can
// answer without re-running a patrol.
func RecurrencePath(home string) string {
	return filepath.Join(home, "state", "recurrences.jsonl")
}

// AppendRecurrences records recurrences seen by a run.
func AppendRecurrences(home string, list []Recurrence) error {
	if len(list) == 0 {
		return nil
	}
	path := RecurrencePath(home)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("create state dir: %w", err)
	}
	file, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("open recurrences: %w", err)
	}
	defer file.Close()
	for _, recurrence := range list {
		raw, err := json.Marshal(recurrence)
		if err != nil {
			return err
		}
		if _, err := file.Write(append(raw, '\n')); err != nil {
			return fmt.Errorf("write recurrences: %w", err)
		}
	}
	return nil
}

// LoadRecurrences reads the recurrence log. A missing file is empty.
func LoadRecurrences(home string) ([]Recurrence, error) {
	path := RecurrencePath(home)
	file, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("open recurrences: %w", err)
	}
	defer file.Close()

	var out []Recurrence
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 64*1024), 1<<20)
	line := 0
	for scanner.Scan() {
		line++
		raw := strings.TrimSpace(scanner.Text())
		if raw == "" {
			continue
		}
		var recurrence Recurrence
		if err := json.Unmarshal([]byte(raw), &recurrence); err != nil {
			return nil, fmt.Errorf("%s line %d: %w", path, line, err)
		}
		out = append(out, recurrence)
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("read recurrences: %w", err)
	}
	return out, nil
}
