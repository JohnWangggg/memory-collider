// Package config loads and validates ~/.memory-collider/config.yaml (设计规格 §5.2, v2).
package config

import (
	"bytes"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/johnwangggg/memory-collider/internal/paths"
)

// Version is the only config schema collider accepts.
const Version = "2"

// Config mirrors the v2 declarative config.
type Config struct {
	Version      string             `yaml:"version"`
	Gateways     map[string]Gateway `yaml:"gateways"`
	Routing      Routing            `yaml:"routing"`
	Redaction    Redaction          `yaml:"redaction"`
	Upstreams    []Upstream         `yaml:"upstreams"`
	LocalSources LocalSources       `yaml:"local_sources"`
	Scopes       Scopes             `yaml:"scopes"`
	// GlobalRulesFile is where scope=global rule proposals land (设计规格 §11).
	// Empty means the default ~/.claude/CLAUDE.md. It is a single file rather
	// than a target list because a global rule is a behavioural note to every
	// future session, not a compiled skill: the four-end compiler has no shape
	// for it, and writing it through installSkills would multiply it into every
	// configured target.
	GlobalRulesFile string `yaml:"global_rules_file,omitempty"`
	// Team is absent for a solo user and set when the upstream list comes from an
	// organization repository (设计规格:521 团队协作模式).
	Team *Team `yaml:"team,omitempty"`
}

// DefaultGlobalRulesFile is the fallback global rules destination: the user-level
// Claude Code memory file, whose magpie-managed section is delimited and whose
// remainder is user territory (设计规格 §11 勘察结论).
const DefaultGlobalRulesFile = "~/.claude/CLAUDE.md"

// GlobalRulesPath resolves the configured global rules file to an absolute path,
// falling back to the default when unset.
func (c *Config) GlobalRulesPath() string {
	path := c.GlobalRulesFile
	if strings.TrimSpace(path) == "" {
		path = DefaultGlobalRulesFile
	}
	return ExpandPath(path)
}

// Team points at the organization's authoritative upstream manifest.
type Team struct {
	Repository string `yaml:"repository,omitempty" json:"repository,omitempty"`
	Ref        string `yaml:"ref,omitempty" json:"ref,omitempty"`
	// ManifestPath is where the manifest sits inside the repository.
	ManifestPath string `yaml:"manifest_path,omitempty" json:"manifest_path,omitempty"`
	// Enforce makes every command refuse to run while the working upstreams
	// differ from the pulled manifest.
	Enforce bool `yaml:"enforce" json:"enforce"`
	// Commit records the manifest revision last pulled.
	Commit string `yaml:"commit,omitempty" json:"commit,omitempty"`
}

// Gateway is one LLM endpoint.
type Gateway struct {
	Provider     string  `yaml:"provider"`
	BaseURL      string  `yaml:"base_url"`
	APIKey       string  `yaml:"api_key"`
	Model        string  `yaml:"model"`
	IsLocal      bool    `yaml:"is_local"`
	TimeoutSec   int     `yaml:"timeout_sec"`
	PricingPer1M Pricing `yaml:"pricing_per_1m,omitempty"`
	// MaxOutputTokens caps one completion. The default (16384) already bounds a
	// runaway generation; reasoning models need the headroom because their
	// thinking bills against the same cap before any content token exists.
	MaxOutputTokens int `yaml:"max_output_tokens,omitempty"`
	// ReasoningEffort optionally bounds thinking depth on openai_compatible
	// reasoning gateways (none | minimal | low | medium | high | xhigh | max).
	ReasoningEffort string `yaml:"reasoning_effort,omitempty"`
}

// Pricing is optional per-gateway cost accounting for the remote budget guard.
type Pricing struct {
	Input  float64 `yaml:"input"`
	Output float64 `yaml:"output"`
}

// Routing decides which gateway runs which stage, and where data may not go.
type Routing struct {
	TraceExtractor    string   `yaml:"trace_extractor"`
	CollisionEngine   string   `yaml:"collision_engine"`
	PrivacySpaces     []string `yaml:"privacy_spaces"`
	PrivacyFailClosed bool     `yaml:"privacy_fail_closed"`
	Budgets           Budgets  `yaml:"budgets"`
}

// Budgets caps a single run.
type Budgets struct {
	MaxTokensPerRun         int     `yaml:"max_tokens_per_run"`
	MaxRemoteCostUSD        float64 `yaml:"max_remote_cost_usd"`
	MaxSuggestionsPerReport int     `yaml:"max_suggestions_per_report"`
	MinConfidence           float64 `yaml:"min_confidence"`
	// MaxSkillTokens is the per-skill always-loaded budget. Crossing it is a
	// warning; growing a skill that is already over it is rejected, because a
	// budget that only ever gets more permissive is not a budget.
	MaxSkillTokens int `yaml:"max_skill_tokens"`
}

// Redaction toggles the masking engine layers.
type Redaction struct {
	BuiltinSecrets   bool   `yaml:"builtin_secrets"`
	EntropyDetection bool   `yaml:"entropy_detection"`
	CustomRulesFile  string `yaml:"custom_rules_file"`
}

// Upstream lifecycle roles control how a subscribed pack enters the pipeline.
const (
	UpstreamRoleActive    = "active"
	UpstreamRoleBenchmark = "benchmark"
	UpstreamRolePilot     = "pilot"
	UpstreamRoleIgnored   = "ignored"
)

// Upstream is one subscribed source of skills (设计规格 FR-1).
type Upstream struct {
	Name string `yaml:"name"`
	Type string `yaml:"type"` // git | local_dir | raw_url | okf
	// Role controls adoption lifecycle: active (default), benchmark (synced, scanned,
	// available to `collider retro`, never bulk-compiled or passively audited),
	// pilot (small-batch observation), or ignored.
	Role  string   `yaml:"role,omitempty"`
	URL   string   `yaml:"url,omitempty"`
	Ref   string   `yaml:"ref,omitempty"`
	Paths []string `yaml:"paths,omitempty"`
	Path  string   `yaml:"path,omitempty"`
	// Tags keeps only skills whose frontmatter carries one of these tags. A
	// shared notes vault mixes skills with prose, and syncing the prose would
	// compile commentary into a guardrail (需求 6.1 item 3).
	Tags     []string      `yaml:"tags,omitempty"`
	Security UpstreamGuard `yaml:"security,omitempty"`
}

// NormalizedRole returns the upstream's lifecycle role, defaulting to "active".
func (u Upstream) NormalizedRole() string {
	role := strings.ToLower(strings.TrimSpace(u.Role))
	if role == "" {
		return UpstreamRoleActive
	}
	return role
}

// IsBenchmarkOnly reports whether the upstream is a read-only reference pool
// ("benchmark" or "ignored") that must never be bulk-compiled to targets or
// rotated through passive audit.
func (u Upstream) IsBenchmarkOnly() bool {
	role := u.NormalizedRole()
	return role == UpstreamRoleBenchmark || role == UpstreamRoleIgnored
}

// UpstreamRole returns the normalized lifecycle role of the named upstream.
func (c *Config) UpstreamRole(name string) string {
	if c == nil || strings.TrimSpace(name) == "" {
		return UpstreamRoleActive
	}
	for _, up := range c.Upstreams {
		if strings.EqualFold(up.Name, name) {
			return up.NormalizedRole()
		}
	}
	return UpstreamRoleActive
}

// IsBenchmarkUpstream reports whether the named upstream is configured as
// benchmark-only or ignored.
func (c *Config) IsBenchmarkUpstream(name string) bool {
	role := c.UpstreamRole(name)
	return role == UpstreamRoleBenchmark || role == UpstreamRoleIgnored
}

// UpstreamGuard gates script execution from fetched skills. Acknowledge is the
// reviewer's per-kind acceptance of blocking finding classes for this one
// upstream (`pipe_to_shell`, `prompt_override`, `hidden_unicode`, ...): a
// keyword scanner cannot tell a quoted prohibition from an instruction, so the
// verdict of last resort belongs to the human who read the finding. Acknowledged
// findings still print on every sync — they are demoted, never silenced.
type UpstreamGuard struct {
	AllowScripts bool     `yaml:"allow_scripts"`
	Acknowledge  []string `yaml:"acknowledge,omitempty"`
}

// LocalSources are the first-class local context adapters (设计规格 FR-2).
type LocalSources struct {
	NowledgeMem NowledgeMem `yaml:"nowledge_mem"`
	ClaudeCode  ClaudeCode  `yaml:"claude_code"`
	OpenCode    OpenCode    `yaml:"opencode"`
	Cursor      Cursor      `yaml:"cursor"`
	Devin       Devin       `yaml:"devin"`
	Omp         Omp         `yaml:"omp"`
}

// NowledgeMem is the MCP adapter config.
type NowledgeMem struct {
	Enabled                   bool     `yaml:"enabled"`
	MCPURL                    string   `yaml:"mcp_url"`
	AppName                   string   `yaml:"app_name"`
	FallbackWorkingMemoryPath string   `yaml:"fallback_working_memory_path"`
	Spaces                    []string `yaml:"spaces"`
}

// ClaudeCode is the JSONL log adapter config.
type ClaudeCode struct {
	Enabled   bool   `yaml:"enabled"`
	SkillsDir string `yaml:"skills_dir"`
	LogsDir   string `yaml:"logs_dir"`
}

// OpenCode is the SQLite session-store adapter config. Its rows carry real tool
// results with an error status, so it needs no inference from prose.
type OpenCode struct {
	Enabled bool   `yaml:"enabled"`
	DBPath  string `yaml:"db_path"`
}

// Cursor is the composer-store adapter config (P2: an internal format).
type Cursor struct {
	Enabled bool   `yaml:"enabled"`
	DBPath  string `yaml:"db_path"`
}

// Devin is the Devin CLI session-store adapter config. Its tool_call_state rows
// carry a structured end status, so like opencode it needs no inference from prose.
type Devin struct {
	Enabled bool   `yaml:"enabled"`
	DBPath  string `yaml:"db_path"`
}

// Omp is the omp session-log adapter config. Its toolResult rows carry a
// structured isError boolean, so like opencode it needs no inference from prose.
type Omp struct {
	Enabled bool   `yaml:"enabled"`
	Dir     string `yaml:"dir"`
}

// Scopes holds the global targets and the project registry.
type Scopes struct {
	Global   Scope          `yaml:"global"`
	Projects []ProjectScope `yaml:"projects"`
}

// Scope is a list of compile targets.
type Scope struct {
	Targets []Target `yaml:"targets"`
}

// ProjectScope binds a project root to spaces and targets.
type ProjectScope struct {
	ID      string   `yaml:"id"`
	Root    string   `yaml:"root"`
	Spaces  []string `yaml:"spaces"`
	Targets []Target `yaml:"targets"`
}

// ResolvedTarget is a Target paired with the scope that owns it. The scope is what
// keeps a project skill out of ~/.claude and a global rule out of every repository:
// without it, installSkills writes every skill to every destination it can find.
type ResolvedTarget struct {
	Target        // the configured destination (Path may still be relative)
	Scope  string // "global" or "project:<id>"
	Root   string // project root; empty for the global scope
}

// Resolved returns the target with its path made absolute for this scope, so a
// project target written as "./AGENTS.md" means the repository's AGENTS.md and
// not the directory collider happened to be started from.
func (r ResolvedTarget) Resolved() Target {
	out := r.Target
	out.Path = ExpandPathIn(r.Target.Path, r.Root)
	return out
}

// ResolvedTargets flattens the scope tree into compile destinations. Disabled and
// MCP targets are kept: the caller knows which ends it can write (the MCP end is
// pushed, never written) and dropping them here would hide a misconfiguration.
func (c *Config) ResolvedTargets() []ResolvedTarget {
	var out []ResolvedTarget
	for _, target := range c.Scopes.Global.Targets {
		out = append(out, ResolvedTarget{Target: target, Scope: "global"})
	}
	for _, project := range c.Scopes.Projects {
		for _, target := range project.Targets {
			out = append(out, ResolvedTarget{Target: target, Scope: "project:" + project.ID, Root: project.Root})
		}
	}
	return out
}

// ProjectScope returns the configured project with this id.
func (c *Config) ProjectScope(id string) (ProjectScope, bool) {
	for _, project := range c.Scopes.Projects {
		if project.ID == id {
			return project, true
		}
	}
	return ProjectScope{}, false
}

// Covers reports whether a target in targetScope may receive a skill from
// skillScope. Only the same scope may: promoting a project-only lesson into the
// global layer is the move 设计规格 forbids, and the reverse — pushing every global
// skill into every configured repository on each apply — is a write into a repo
// nobody asked to touch. A repository that wants a shared rule takes a project
// copy of it.
func Covers(targetScope, skillScope string) bool {
	return NormalizeScope(targetScope) == NormalizeScope(skillScope)
}

// NormalizeScope maps an empty or malformed scope onto the global one. A scope
// that names a project it cannot parse still comes back verbatim, so a typo stays
// visible instead of silently becoming global.
func NormalizeScope(scope string) string {
	scope = strings.TrimSpace(scope)
	if scope == "" {
		return "global"
	}
	return scope
}

// ScopeForProject is the scope label a configured project's skills carry.
func ScopeForProject(id string) string {
	if id == "" {
		return "global"
	}
	return "project:" + id
}

// ProjectID splits a project scope back into its id.
func ProjectID(scope string) (string, bool) {
	if !strings.HasPrefix(scope, "project:") {
		return "", false
	}
	id := strings.TrimPrefix(scope, "project:")
	if id == "" {
		return "", false
	}
	return id, true
}

// Target is one write destination (设计规格 FR-5 four-end compiler).
type Target struct {
	Type          string `yaml:"type"` // claude_code | agents_standard | cursor | agents_md | nowledge_mem_mcp
	Path          string `yaml:"path,omitempty"`
	MCPURL        string `yaml:"mcp_url,omitempty"`
	Mode          string `yaml:"mode,omitempty"`
	MaxTokens     int    `yaml:"max_tokens,omitempty"`
	SymlinkPolicy string `yaml:"symlink_policy,omitempty"`
}

// Severity ranks a validation problem.
type Severity string

const (
	// SeverityError blocks the command.
	SeverityError Severity = "error"
	// SeverityWarn is reported but does not block.
	SeverityWarn Severity = "warn"
)

// Problem is one validation finding.
type Problem struct {
	Severity Severity
	Field    string
	Detail   string
}

func (p Problem) String() string {
	return fmt.Sprintf("%-5s %-40s %s", p.Severity, p.Field, p.Detail)
}

var envRefPattern = regexp.MustCompile(`^\$\{[A-Za-z_][A-Za-z0-9_]*\}$`)

// Load reads and strictly decodes the config at path.
func Load(path string) (*Config, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	cfg := &Config{}
	decoder := yaml.NewDecoder(bytes.NewReader(raw))
	decoder.KnownFields(true)
	if err := decoder.Decode(cfg); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	return cfg, nil
}

// Save writes the config as 0600 YAML.
func Save(cfg *Config, path string) error {
	raw, err := cfg.Marshal()
	if err != nil {
		return err
	}
	return paths.WriteSecretFile(path, raw)
}

// Marshal renders the config as YAML with a leading schema comment.
func (c *Config) Marshal() ([]byte, error) {
	var buf bytes.Buffer
	buf.WriteString("# Memory Collider config (v2). 0600. Never store a literal API key here:\n")
	buf.WriteString("# use ${ENV_VAR} so the secret stays in your environment.\n")
	encoder := yaml.NewEncoder(&buf)
	encoder.SetIndent(2)
	if err := encoder.Encode(c); err != nil {
		return nil, fmt.Errorf("encode config: %w", err)
	}
	if err := encoder.Close(); err != nil {
		return nil, fmt.Errorf("encode config: %w", err)
	}
	return buf.Bytes(), nil
}

// SortedGatewayNames returns gateway names in a stable order.
func (c *Config) SortedGatewayNames() []string {
	names := make([]string, 0, len(c.Gateways))
	for name := range c.Gateways {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// Validate checks the constraints the design makes hard rules.
func (c *Config) Validate() []Problem {
	var problems []Problem
	add := func(sev Severity, field, format string, args ...any) {
		problems = append(problems, Problem{Severity: sev, Field: field, Detail: fmt.Sprintf(format, args...)})
	}

	if c.Version != Version {
		add(SeverityError, "version", "got %q, want %q", c.Version, Version)
	}
	if len(c.Gateways) == 0 {
		add(SeverityError, "gateways", "no gateway defined")
	}

	names := c.SortedGatewayNames()
	for _, name := range names {
		gw := c.Gateways[name]
		field := "gateways." + name
		if gw.Provider == "" {
			add(SeverityError, field+".provider", "required (openai_compatible | anthropic_compatible)")
		}
		if gw.BaseURL == "" {
			add(SeverityError, field+".base_url", "required")
		}
		if gw.Model == "" {
			add(SeverityError, field+".model", "required")
		}
		switch {
		case gw.IsLocal:
		case envRefPattern.MatchString(gw.APIKey):
		case gw.APIKey == "":
			add(SeverityError, field+".api_key", "remote gateway needs ${ENV_VAR}")
		case LoopbackURL(gw.BaseURL):
			// A key for a process on this machine cannot leak past it. Warn rather
			// than fail: a forwarding proxy could pass the header upstream, and the
			// user should know that is the assumption they are making.
			add(SeverityWarn, field+".api_key", "literal key on a loopback gateway: fine only if it does not forward the header upstream")
		default:
			add(SeverityError, field+".api_key", "literal key in config: use ${ENV_VAR} instead")
		}
		if !gw.IsLocal && gw.PricingPer1M.Input == 0 && gw.PricingPer1M.Output == 0 && c.Routing.Budgets.MaxRemoteCostUSD > 0 {
			add(SeverityWarn, field+".pricing_per_1m", "remote cost budget is enabled but cannot be enforced without pricing")
		}
		// A negative timeout is not "no timeout", it is a config the HTTP client
		// silently turns into "already expired". 0 is allowed and means the default.
		if gw.TimeoutSec < 0 {
			add(SeverityError, field+".timeout_sec", "got %d, want >= 0 (0 uses the %ds default)", gw.TimeoutSec, DefaultTimeoutSec)
		}
		if effort := strings.ToLower(strings.TrimSpace(gw.ReasoningEffort)); effort != "" {
			switch effort {
			case "none", "minimal", "low", "medium", "high", "xhigh", "max":
			default:
				add(SeverityError, field+".reasoning_effort", "unknown reasoning_effort %q (want none | minimal | low | medium | high | xhigh | max)", gw.ReasoningEffort)
			}
		}
	}

	defined := make(map[string]bool, len(names))
	for _, name := range names {
		defined[name] = true
	}
	for _, ref := range []struct{ field, name string }{
		{"routing.trace_extractor", c.Routing.TraceExtractor},
		{"routing.collision_engine", c.Routing.CollisionEngine},
	} {
		if ref.name == "" {
			add(SeverityError, ref.field, "required")
			continue
		}
		if !defined[ref.name] {
			add(SeverityError, ref.field, "unknown gateway %q", ref.name)
		}
	}

	if !c.Routing.PrivacyFailClosed {
		add(SeverityError, "routing.privacy_fail_closed", "must be true: falling back to a remote gateway leaks private data")
	}
	if c.Routing.Budgets.MinConfidence <= 0 || c.Routing.Budgets.MinConfidence > 1 {
		add(SeverityError, "routing.budgets.min_confidence", "got %v, want (0, 1]", c.Routing.Budgets.MinConfidence)
	}
	if c.Routing.Budgets.MaxSkillTokens < 0 {
		add(SeverityError, "routing.budgets.max_skill_tokens", "got %d, want >= 0", c.Routing.Budgets.MaxSkillTokens)
	}
	if !c.Redaction.BuiltinSecrets {
		add(SeverityError, "redaction.builtin_secrets", "L1 redaction is not optional (设计规格 §6.3)")
	}

	upstreamNames := make(map[string]bool, len(c.Upstreams))
	for i, up := range c.Upstreams {
		field := fmt.Sprintf("upstreams[%d]", i)
		switch {
		case up.Name == "":
			add(SeverityError, field+".name", "required")
		case upstreamNames[up.Name]:
			add(SeverityError, field+".name", "duplicate %q", up.Name)
		}
		upstreamNames[up.Name] = true
		switch up.NormalizedRole() {
		case UpstreamRoleActive, UpstreamRoleBenchmark, UpstreamRolePilot, UpstreamRoleIgnored:
		default:
			add(SeverityError, field+".role", "unknown role %q (want active | benchmark | pilot | ignored)", up.Role)
		}
		switch up.Type {
		case "git":
			if up.URL == "" {
				add(SeverityError, field+".url", "git upstream needs url")
			}
			if up.Ref == "" {
				add(SeverityWarn, field+".ref", "unpinned ref: D9 wants a branch/tag/commit lock")
			}
		case "local_dir":
			if up.Path == "" {
				add(SeverityError, field+".path", "local_dir upstream needs path")
			}
		case "okf":
			if up.Path == "" {
				add(SeverityError, field+".path", "okf upstream needs path to the knowledge pack root")
			}
		case "raw_url":
			if up.URL == "" {
				add(SeverityError, field+".url", "raw_url upstream needs url")
			}
		case "":
			add(SeverityError, field+".type", "required (git | local_dir | raw_url | okf)")
		default:
			add(SeverityError, field+".type", "unknown %q", up.Type)
		}
	}

	if c.LocalSources.ClaudeCode.Enabled && c.LocalSources.ClaudeCode.SkillsDir == "" {
		add(SeverityWarn, "local_sources.claude_code.skills_dir", "empty: ~/.claude/skills is assumed")
	}
	if c.LocalSources.NowledgeMem.Enabled && c.LocalSources.NowledgeMem.MCPURL == "" {
		add(SeverityWarn, "local_sources.nowledge_mem.mcp_url", "empty: the nmem CLI fallback is used")
	}

	if c.Team != nil && c.Team.Enforce && c.Team.Repository == "" {
		add(SeverityError, "team.repository", "required when team.enforce is on")
	}

	problems = append(problems, validateTargets("scopes.global.targets", c.Scopes.Global.Targets)...)
	projectIDs := make(map[string]bool, len(c.Scopes.Projects))
	for i, proj := range c.Scopes.Projects {
		field := fmt.Sprintf("scopes.projects[%d]", i)
		switch {
		case proj.ID == "":
			add(SeverityError, field+".id", "required")
		case projectIDs[proj.ID]:
			add(SeverityError, field+".id", "duplicate %q", proj.ID)
		case !safeScopeID(proj.ID):
			// The id becomes a directory under canonical/projects/, so a separator
			// or dot-dot would place a skill outside it — a config typo must not
			// decide where files land.
			add(SeverityError, field+".id", "must be a plain directory name, got %q", proj.ID)
		}
		projectIDs[proj.ID] = true
		if proj.Root == "" {
			add(SeverityError, field+".root", "required")
		}
		problems = append(problems, validateTargets(field+".targets", proj.Targets)...)
	}
	return problems
}

// safeScopeID reports whether id is usable as one path element.
func safeScopeID(id string) bool {
	if id == "." || id == ".." {
		return false
	}
	return !strings.ContainsAny(id, "/\\")
}

func validateTargets(field string, targets []Target) []Problem {
	var problems []Problem
	seen := make(map[string]bool, len(targets))
	for i, tgt := range targets {
		f := fmt.Sprintf("%s[%d]", field, i)
		switch tgt.Type {
		case "claude_code", "agents_standard", "agents_md", "cursor":
			if tgt.Path == "" {
				problems = append(problems, Problem{SeverityError, f + ".path", "required for " + tgt.Type})
			}
		case "nowledge_mem_mcp":
			if tgt.MCPURL == "" {
				problems = append(problems, Problem{SeverityError, f + ".mcp_url", "required for nowledge_mem_mcp"})
			}
			switch tgt.Mode {
			case "propose_and_check", "propose_only", "disabled", "":
			default:
				problems = append(problems, Problem{SeverityError, f + ".mode", "unknown " + tgt.Mode})
			}
		case "":
			problems = append(problems, Problem{SeverityError, f + ".type", "required"})
		default:
			problems = append(problems, Problem{SeverityError, f + ".type", "unknown " + tgt.Type})
		}
		// The policy decides whether the compiler writes through a symlink into
		// another tool's tree, so a typo must not fall back to a default silently.
		switch tgt.SymlinkPolicy {
		case "", "skip_with_warning", "follow_canonical", "copy_detach":
		default:
			problems = append(problems, Problem{SeverityError, f + ".symlink_policy",
				"unknown " + tgt.SymlinkPolicy + " (want skip_with_warning, follow_canonical or copy_detach)"})
		}
		key := strings.Join([]string{tgt.Type, tgt.Path, tgt.MCPURL}, "|")
		if seen[key] {
			problems = append(problems, Problem{SeverityError, f, "duplicate target " + tgt.Type})
		}
		seen[key] = true
	}
	return problems
}

// HasErrors reports whether any problem blocks a command.
func HasErrors(problems []Problem) bool {
	for _, p := range problems {
		if p.Severity == SeverityError {
			return true
		}
	}
	return false
}

// ExpandPath resolves a leading ~ against the user home. An unresolvable home
// leaves the path untouched so the caller reports the original string. Only ~
// itself and ~/ (or the Windows spelling) expand; ~name is a literal path, not
// a home lookup this tool cannot perform portably.
func ExpandPath(path string) string {
	if path == "" || !strings.HasPrefix(path, "~") {
		return path
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return path
	}
	if path == "~" {
		return home
	}
	if strings.HasPrefix(path, "~/") || strings.HasPrefix(path, `~\`) {
		return filepath.Join(home, filepath.FromSlash(path[2:]))
	}
	return path
}

// ExpandPathIn resolves a target path against the root of the scope that owns it.
// A project target is written relative to its repository (设计规格: `./AGENTS.md`),
// so without a root it would land wherever collider was started. An absolute or
// ~-rooted path ignores the root: the user already said where it goes.
func ExpandPathIn(path, root string) string {
	if path == "" {
		return ""
	}
	if strings.HasPrefix(path, "~") || paths.IsAbs(path) {
		return ExpandPath(path)
	}
	if root == "" {
		return path
	}
	return filepath.Join(ExpandPath(root), path)
}

// ErrNoConfig is returned when no config exists yet.
var ErrNoConfig = errors.New("config not found: run `collider init` first")

// LoopbackURL reports whether the URL host is exactly a loopback form. Hosts
// that merely resolve to loopback are user configuration a string check cannot
// prove, so they do not count.
//
// It is exported because `collider doctor` asks the same question and used to
// keep its own copy: two implementations of one security predicate drift on the
// first edit that lands in only one of them.
func LoopbackURL(rawURL string) bool {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	host := strings.ToLower(parsed.Hostname())
	return host == "localhost" || host == "127.0.0.1" || host == "::1" || strings.HasSuffix(host, ".localhost")
}
