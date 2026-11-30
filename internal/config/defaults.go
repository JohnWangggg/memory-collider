package config

import (
	"path/filepath"
)

// DefaultTimeoutSec is how long a gateway call may take when `timeout_sec` is
// absent. It is the difference between "the gateway is slow" and "the run hangs":
// an omitted value reaches http.Client as 0, which means wait forever.
const DefaultTimeoutSec = 120

// Default returns the config `collider init` writes on a fresh machine.
//
// Gateway names and the fail-closed privacy defaults follow 设计规格 §5.2. The
// upstream, project and skill inventories are empty on purpose: `collider init`
// detects what exists instead of inventing subscriptions the user never asked for.
func Default(home string) *Config {
	return &Config{
		Version: Version,
		Gateways: map[string]Gateway{
			"local_mlx": {
				Provider:   "openai_compatible",
				BaseURL:    "http://127.0.0.1:8080/v1",
				APIKey:     "local",
				Model:      "qwen3-32b-instruct",
				IsLocal:    true,
				TimeoutSec: DefaultTimeoutSec,
			},
			"remote_smart": {
				Provider:     "anthropic_compatible",
				BaseURL:      "https://your-gateway.example.com/v1",
				APIKey:       "${MEMORY_COLLIDER_REMOTE_KEY}",
				Model:        "claude-sonnet-4-5",
				IsLocal:      false,
				TimeoutSec:   DefaultTimeoutSec,
				PricingPer1M: Pricing{Input: 3.0, Output: 15.0},
			},
		},
		Routing: Routing{
			TraceExtractor:    "local_mlx",
			CollisionEngine:   "remote_smart",
			PrivacySpaces:     []string{},
			PrivacyFailClosed: true,
			Budgets: Budgets{
				MaxTokensPerRun:         150000,
				MaxRemoteCostUSD:        0.50,
				MaxSuggestionsPerReport: 8,
				MinConfidence:           0.75,
				MaxSkillTokens:          2500,
			},
		},
		Redaction: Redaction{
			BuiltinSecrets:   true,
			EntropyDetection: true,
			CustomRulesFile:  filepath.Join(home, "redaction.yaml"),
		},
		Upstreams: []Upstream{},
		LocalSources: LocalSources{
			NowledgeMem: NowledgeMem{
				Enabled:                   true,
				MCPURL:                    "http://127.0.0.1:14242/mcp",
				AppName:                   "Memory Collider",
				FallbackWorkingMemoryPath: "~/ai-now/memory.md",
				Spaces:                    []string{"default"},
			},
			Cursor: Cursor{
				Enabled: false,
				DBPath:  "~/Library/Application Support/Cursor/User/globalStorage/state.vscdb",
			},
			OpenCode: OpenCode{
				Enabled: false,
				DBPath:  "~/.local/share/opencode/opencode.db",
			},
			Devin: Devin{
				Enabled: false,
				DBPath:  "~/.local/share/devin/cli/sessions.db",
			},
			Omp: Omp{
				Enabled: false,
				Dir:     "~/.omp/agent/sessions",
			},
			ClaudeCode: ClaudeCode{
				Enabled:   true,
				SkillsDir: "~/.claude/skills",
				LogsDir:   "~/.claude/projects",
			},
		},
		Scopes: Scopes{
			Global: Scope{
				Targets: []Target{
					{Type: "claude_code", Path: "~/.claude/skills", SymlinkPolicy: "skip_with_warning"},
					{Type: "agents_standard", Path: "~/.agents/skills", SymlinkPolicy: "skip_with_warning"},
					{Type: "nowledge_mem_mcp", MCPURL: "http://127.0.0.1:14242/mcp", Mode: "propose_and_check"},
				},
			},
			Projects: []ProjectScope{},
		},
	}
}
