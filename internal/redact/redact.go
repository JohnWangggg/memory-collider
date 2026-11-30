// Package redact is the mandatory L1 + optional L2 masking engine (设计规格 §6.3).
//
// L1 is deterministic and cannot be disabled before remote egress: secrets, RFC1918
// addresses and contextual high-entropy values are masked even when the caller
// would rather not. L2 is the user's own business dictionary. Every match is
// counted, because a run that silently masked nothing is a run whose egress was
// not audited.
package redact

import (
	"fmt"
	"math"
	"os"
	"regexp"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/johnwangggg/memory-collider/internal/config"
)

// Stats is per-run redaction accounting. The zero value means "nothing matched",
// which is a claim about the text, not about the engine.
type Stats struct {
	Secrets    int `json:"secrets_masked"`
	Network    int `json:"ips_domains_masked"`
	Entropy    int `json:"entropy_masked"`
	CustomTerm int `json:"custom_terms_masked"`
}

// Total is the number of replacements across every layer.
func (s Stats) Total() int { return s.Secrets + s.Network + s.Entropy + s.CustomTerm }

// Add folds another run's stats into this one.
func (s *Stats) Add(other Stats) {
	s.Secrets += other.Secrets
	s.Network += other.Network
	s.Entropy += other.Entropy
	s.CustomTerm += other.CustomTerm
}

// Placeholders are exported so reports and the TUI can recognise masked text.
const (
	PlaceholderPrivateKey = "<REDACTED_PRIVATE_KEY>"
	PlaceholderAPIKey     = "<REDACTED_API_KEY>"
	PlaceholderEntropy    = "<REDACTED_HIGH_ENTROPY>"
)

type rule struct {
	name        string
	pattern     *regexp.Regexp
	replacement string
}

// secretRules mirror phase0/collider_proto/redactor.py: every one is a credential shape
// that must never leave the machine, so they are compiled once at package load.
//
// The provider prefixes are here because a truncated or re-typed key loses the
// assignment around it: `sk_live_...` pasted into a shell line is still a secret,
// and the entropy rule only fires when the key name survived next to it.
var secretRules = []rule{
	// A private key cut off before its END line is still a private key, and the
	// old pattern masked nothing at all in that case. `\z` extends the match to the
	// end of the text so the body cannot leak behind an unterminated header.
	{"pem_private_key", regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*?(?:-----END [A-Z0-9 ]*PRIVATE KEY-----|\z)`), PlaceholderPrivateKey},
	{"anthropic_key", regexp.MustCompile(`\bsk-ant-[A-Za-z0-9_\-]{16,}\b`), "<REDACTED_ANTHROPIC_KEY>"},
	{"openai_key", regexp.MustCompile(`\bsk-(?:proj-)?[A-Za-z0-9_\-]{20,}\b`), PlaceholderAPIKey},
	{"stripe_key", regexp.MustCompile(`\b(?:sk|rk)_(?:live|test)_[A-Za-z0-9]{16,}\b`), "<REDACTED_STRIPE_KEY>"},
	{"github_pat", regexp.MustCompile(`\b(?:ghp|gho|ghu|ghs|ghr)_[A-Za-z0-9]{20,}\b`), "<REDACTED_GITHUB_TOKEN>"},
	{"github_fine_pat", regexp.MustCompile(`\bgithub_pat_[A-Za-z0-9_]{20,}\b`), "<REDACTED_GITHUB_TOKEN>"},
	{"gitlab_pat", regexp.MustCompile(`\bglpat-[A-Za-z0-9_\-]{20,}\b`), "<REDACTED_GITLAB_TOKEN>"},
	{"aws_access_key", regexp.MustCompile(`\b(?:AKIA|ASIA)[0-9A-Z]{16}\b`), "<REDACTED_AWS_KEY>"},
	{"slack_token", regexp.MustCompile(`\bxox[baprs]-[A-Za-z0-9\-]{10,}\b`), "<REDACTED_SLACK_TOKEN>"},
	{"google_api_key", regexp.MustCompile(`\bAIza[0-9A-Za-z_\-]{35}\b`), "<REDACTED_GOOGLE_KEY>"},
	{"huggingface_token", regexp.MustCompile(`\bhf_[A-Za-z0-9]{30,}\b`), "<REDACTED_HF_TOKEN>"},
	{"npm_token", regexp.MustCompile(`\bnpm_[A-Za-z0-9]{36}\b`), "<REDACTED_NPM_TOKEN>"},
	{"jwt_token", regexp.MustCompile(`\beyJ[A-Za-z0-9_\-]{10,}\.[A-Za-z0-9_\-]{10,}\.[A-Za-z0-9_\-]{10,}\b`), "<REDACTED_JWT>"},
	{"bearer_token", regexp.MustCompile(`(?i)(Bearer\s+)[A-Za-z0-9._\-+/=]{16,}`), "${1}<REDACTED_BEARER_TOKEN>"},
	// The user half is optional: `redis://:hunter2@cache` is how a connection string
	// with a password and no username is written, and it leaked the password.
	{"db_uri_creds", regexp.MustCompile(`\b((?:postgres|postgresql|mysql|mongodb(?:\+srv)?|redis|amqp)://[^:/\s@]*:)([^@\s]+)(@)`), "${1}<REDACTED_PASSWORD>${3}"},
}

var networkRules = []rule{
	{"rfc1918_10", regexp.MustCompile(`\b10(?:\.(?:25[0-5]|2[0-4]\d|1\d\d|[1-9]?\d)){3}\b`), "<REDACTED_INTERNAL_IP>"},
	{"rfc1918_172", regexp.MustCompile(`\b172\.(?:1[6-9]|2\d|3[01])(?:\.(?:25[0-5]|2[0-4]\d|1\d\d|[1-9]?\d)){2}\b`), "<REDACTED_INTERNAL_IP>"},
	{"rfc1918_192", regexp.MustCompile(`\b192\.168(?:\.(?:25[0-5]|2[0-4]\d|1\d\d|[1-9]?\d)){2}\b`), "<REDACTED_INTERNAL_IP>"},
	// (?i): `Acme.Corp` and `BUILD.INTERNAL` are the same network as their
	// lowercase spelling, and the old case-sensitive rule only caught the lowercase.
	{"internal_domain", regexp.MustCompile(`(?i)\b[a-zA-Z0-9\-]+(?:\.[a-zA-Z0-9\-]+)*\.(?:internal|corp|lan|intranet|localdomain)\b`), "<REDACTED_INTERNAL_DOMAIN>"},
}

// entropyRule finds a secret-shaped key followed by a long token. The value is
// measured before masking: a low-entropy candidate is a word, not a secret.
//
// The key may carry a prefix and a suffix (`AWS_SECRET_ACCESS_KEY`,
// `DB_PASSWORD_PROD`) and may be quoted (`{"api_key": "..."}`), because those are
// the shapes env files and JSON configs actually use. The value may hold the
// characters a generated password holds (`.`, `@`, `!`). The key name is part of
// group 1 so the masked line still says which variable was masked.
var entropyRule = regexp.MustCompile(`(?i)((?:[A-Za-z0-9_.\-]*(?:api[_-]?key|apikey|secret|token|password|passwd|auth|credential|private[_-]?key)[A-Za-z0-9_.\-]*)\s*["']?\s*[:=]\s*["']?)([A-Za-z0-9+/=_\-\.@!]{20,})(["']?)`)

// DefaultEntropyThreshold matches phase0. Lower catches more and masks prose.
const DefaultEntropyThreshold = 3.7

// CustomTerm is one L2 dictionary entry. The longest term wins so a short term
// cannot shadow a longer one that contains it.
type CustomTerm struct {
	Term        string
	Placeholder string
}

// Engine applies L1 always and L2 when the user configured any.
type Engine struct {
	customTerms      []CustomTerm
	customRegexes    []rule
	entropyEnabled   bool
	entropyThreshold float64
}

// Options configure the engine. Zero entropyThreshold means the default.
type Options struct {
	CustomTerms      map[string]string
	CustomRegexes    []CustomRegex
	EntropyEnabled   bool
	EntropyThreshold float64
}

// CustomRegex is one user pattern.
type CustomRegex struct {
	Name        string
	Pattern     string
	Replacement string
}

// New builds an engine. A bad custom pattern is an error, never a silently weaker
// engine: an invalid dictionary means the run should stop, not mask less.
func New(opts Options) (*Engine, error) {
	engine := &Engine{entropyEnabled: opts.EntropyEnabled, entropyThreshold: opts.EntropyThreshold}
	if engine.entropyThreshold <= 0 {
		engine.entropyThreshold = DefaultEntropyThreshold
	}
	for term, placeholder := range opts.CustomTerms {
		if term == "" {
			continue
		}
		engine.customTerms = append(engine.customTerms, CustomTerm{Term: term, Placeholder: placeholder})
	}
	sort.SliceStable(engine.customTerms, func(i, j int) bool {
		return len([]rune(engine.customTerms[i].Term)) > len([]rune(engine.customTerms[j].Term))
	})
	for _, entry := range opts.CustomRegexes {
		pattern, err := regexp.Compile(entry.Pattern)
		if err != nil {
			return nil, fmt.Errorf("custom_regexes[%s]: %w", entry.Name, err)
		}
		engine.customRegexes = append(engine.customRegexes, rule{entry.Name, pattern, entry.Replacement})
	}
	return engine, nil
}

// DictionaryFile is the on-disk L2 shape.
//
// `spaces` is the per-Space half of the dictionary (设计规格 FR-3 L2: 「按 Space
// 配置公司/客户/项目代号」). One customer's codename must not be masked in
// another customer's transcripts — a global-only dictionary either over-masks
// every space or leaks the one it was written for.
type DictionaryFile struct {
	CustomTerms   map[string]string `yaml:"custom_terms"`
	CustomRegexes []struct {
		Name        string `yaml:"name"`
		Pattern     string `yaml:"pattern"`
		Replacement string `yaml:"replacement"`
	} `yaml:"custom_regexes"`
	Spaces map[string]SpaceDictionary `yaml:"spaces"`
}

// SpaceDictionary is one Space's terms, layered on top of the global ones.
type SpaceDictionary struct {
	CustomTerms   map[string]string `yaml:"custom_terms"`
	CustomRegexes []struct {
		Name        string `yaml:"name"`
		Pattern     string `yaml:"pattern"`
		Replacement string `yaml:"replacement"`
	} `yaml:"custom_regexes"`
}

// Spaces resolves the engine for one Space. L1 never depends on it: an absent
// space is the global engine, not an unmasked one.
type Spaces struct {
	global  *Engine
	bySpace map[string]*Engine
	regexes []CustomRegex
	names   []string
}

// For returns the engine that must mask a Space's text. An unregistered space
// gets the global dictionary; there is no path that returns nil.
func (s *Spaces) For(spaceID string) *Engine {
	if s == nil {
		return nil
	}
	if engine, ok := s.bySpace[spaceID]; ok {
		return engine
	}
	return s.global
}

// Global is the engine used for text with no Space attribution.
func (s *Spaces) Global() *Engine {
	if s == nil {
		return nil
	}
	return s.global
}

// SpaceIDs lists the Spaces that carry their own dictionary, sorted.
func (s *Spaces) SpaceIDs() []string {
	if s == nil {
		return nil
	}
	return append([]string(nil), s.names...)
}

// Regexes is every custom regex across the global and the per-space
// dictionaries, for `collider doctor` and the audit view.
func (s *Spaces) Regexes() []CustomRegex { return s.regexes }

// readDictionary loads the L2 file the user named in redaction.custom_rules_file.
//
// An empty setting means "no dictionary": L1 runs alone and that is not an error.
// A path the user did write down and that does not exist is an error, because the
// alternative — the old behaviour — was a run that masked with L1 only while its
// user believed their company codenames were covered. 设计规格:287 documents the
// setting as `"~/.memory-collider/redaction.yaml"`, so `~` is expanded here rather than
// relying on every caller to remember.
func readDictionary(configured string) (raw []byte, path string, err error) {
	if strings.TrimSpace(configured) == "" {
		return nil, "", nil
	}
	path = config.ExpandPath(configured)
	raw, err = os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, path, fmt.Errorf("redaction dictionary %s does not exist: fix redaction.custom_rules_file in config.yaml, or leave it empty to run with the built-in rules only", path)
		}
		return nil, path, fmt.Errorf("redaction dictionary %s: %w", path, err)
	}
	return raw, path, nil
}

// LoadSpaces reads the L2 dictionary and builds one engine per configured Space.
// Every space engine inherits the global terms and adds its own, because a
// Space-scoped dictionary is an extension, not a replacement — dropping the
// global entries for one space would quietly unmask what the user wrote there.
func LoadSpaces(configured string) (*Spaces, error) {
	raw, path, err := readDictionary(configured)
	if err != nil {
		return nil, err
	}
	if raw == nil {
		global, buildErr := New(Options{EntropyEnabled: true})
		if buildErr != nil {
			return nil, buildErr
		}
		return &Spaces{global: global, bySpace: map[string]*Engine{}}, nil
	}
	var parsed DictionaryFile
	if err := yaml.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}

	globalRegexes, err := compileRegexes(path, "custom_regexes", parsed.CustomRegexes)
	if err != nil {
		return nil, err
	}
	global, err := New(Options{
		CustomTerms:    parsed.CustomTerms,
		CustomRegexes:  globalRegexes,
		EntropyEnabled: true,
	})
	if err != nil {
		return nil, err
	}

	spaces := &Spaces{global: global, bySpace: map[string]*Engine{}, regexes: globalRegexes}
	for name, dictionary := range parsed.Spaces {
		if name == "" {
			return nil, fmt.Errorf("%s: spaces: empty space name", path)
		}
		spaceRegexes, err := compileRegexes(path, "spaces."+name+".custom_regexes", dictionary.CustomRegexes)
		if err != nil {
			return nil, err
		}
		terms := mergeTerms(parsed.CustomTerms, dictionary.CustomTerms)
		engine, err := New(Options{
			CustomTerms:    terms,
			CustomRegexes:  append(append([]CustomRegex(nil), globalRegexes...), spaceRegexes...),
			EntropyEnabled: true,
		})
		if err != nil {
			return nil, fmt.Errorf("%s: spaces.%s: %w", path, name, err)
		}
		spaces.bySpace[name] = engine
		spaces.regexes = append(spaces.regexes, spaceRegexes...)
		spaces.names = append(spaces.names, name)
	}
	sort.Strings(spaces.names)
	return spaces, nil
}

// mergeTerms layers a space's terms over the global ones. The space wins on a
// shared key: the narrower dictionary is the one the user just wrote.
func mergeTerms(global, space map[string]string) map[string]string {
	if len(global) == 0 && len(space) == 0 {
		return nil
	}
	merged := make(map[string]string, len(global)+len(space))
	for term, placeholder := range global {
		merged[term] = placeholder
	}
	for term, placeholder := range space {
		merged[term] = placeholder
	}
	return merged
}

func compileRegexes(path, section string, raw []struct {
	Name        string `yaml:"name"`
	Pattern     string `yaml:"pattern"`
	Replacement string `yaml:"replacement"`
}) ([]CustomRegex, error) {
	out := make([]CustomRegex, 0, len(raw))
	for _, entry := range raw {
		if entry.Name == "" || entry.Pattern == "" {
			return nil, fmt.Errorf("%s: %s: a custom regex needs a name and a pattern", path, section)
		}
		out = append(out, CustomRegex{Name: entry.Name, Pattern: entry.Pattern, Replacement: entry.Replacement})
	}
	return out, nil
}

// Load reads the L2 dictionary. An empty path is an empty dictionary, not an
// error: L1 does not depend on it — but a named file that is not there is an
// error, see readDictionary.
func Load(configured string) (*Engine, []CustomRegex, error) {
	opts := Options{EntropyEnabled: true}
	raw, path, err := readDictionary(configured)
	if err != nil {
		return nil, nil, err
	}
	if raw == nil {
		engine, buildErr := New(opts)
		return engine, nil, buildErr
	}
	var parsed DictionaryFile
	if err := yaml.Unmarshal(raw, &parsed); err != nil {
		return nil, nil, fmt.Errorf("%s: %w", path, err)
	}
	var regexes []CustomRegex
	for _, entry := range parsed.CustomRegexes {
		regexes = append(regexes, CustomRegex{Name: entry.Name, Pattern: entry.Pattern, Replacement: entry.Replacement})
	}
	opts.CustomTerms = parsed.CustomTerms
	opts.CustomRegexes = regexes
	engine, buildErr := New(opts)
	return engine, regexes, buildErr
}

// Redact masks one string and reports what it changed.
func (e *Engine) Redact(text string) (string, Stats) {
	stats := Stats{}
	if e == nil || text == "" {
		return text, stats
	}
	result := text
	var hit int
	for _, secret := range secretRules {
		result, hit = replaceAll(result, secret)
		stats.Secrets += hit
	}
	for _, network := range networkRules {
		result, hit = replaceAll(result, network)
		stats.Network += hit
	}
	if e.entropyEnabled {
		result = entropyRule.ReplaceAllStringFunc(result, func(match string) string {
			groups := entropyRule.FindStringSubmatch(match)
			if groups == nil {
				return match
			}
			candidate := groups[2]
			if strings.HasPrefix(candidate, "<REDACTED_") {
				return match
			}
			if ShannonEntropy(candidate) < e.entropyThreshold {
				return match
			}
			stats.Entropy++
			return groups[1] + PlaceholderEntropy + groups[3]
		})
	}
	for _, term := range e.customTerms {
		occurrences := strings.Count(result, term.Term)
		if occurrences == 0 {
			continue
		}
		result = strings.ReplaceAll(result, term.Term, term.Placeholder)
		stats.CustomTerm += occurrences
	}
	for _, custom := range e.customRegexes {
		result, hit = replaceAll(result, custom)
		stats.CustomTerm += hit
	}
	return result, stats
}

func replaceAll(text string, one rule) (string, int) {
	var count int
	result := one.pattern.ReplaceAllStringFunc(text, func(match string) string {
		// Already masked. Without this, `postgres://u:<REDACTED_PASSWORD>@h` matches
		// again and a second pass would report secrets it did not mask.
		if strings.Contains(match, "<REDACTED_") {
			return match
		}
		count++
		return one.pattern.ReplaceAllString(match, one.replacement)
	})
	return result, count
}

// ShannonEntropy measures how surprising a string is, in bits per character.
func ShannonEntropy(value string) float64 {
	if value == "" {
		return 0
	}
	counts := map[rune]int{}
	for _, char := range value {
		counts[char]++
	}
	length := float64(len([]rune(value)))
	total := 0.0
	for _, count := range counts {
		share := float64(count) / length
		total -= share * math.Log2(share)
	}
	return total
}

// RedactL1 runs only the mandatory layers, ignoring any L2 configuration. `collider
// doctor` uses it to prove the engine still matches without printing a secret.
func RedactL1(text string) (string, Stats) {
	return (&Engine{entropyEnabled: true, entropyThreshold: DefaultEntropyThreshold}).Redact(text)
}
