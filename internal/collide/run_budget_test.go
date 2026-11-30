package collide

import (
	"testing"

	"github.com/johnwangggg/memory-collider/internal/config"
)

// TestNewRunnerSharesOneLedgerAcrossStages is the run-level half of the budget fix:
// each client used to get its own Budget, so Stage 1 and Stage 2 each spent the
// full allowance and a run could cost twice what the config permits.
func TestNewRunnerSharesOneLedgerAcrossStages(t *testing.T) {
	gateway := config.Gateway{
		Provider:   "openai_compatible",
		BaseURL:    "http://127.0.0.1:8080/v1",
		APIKey:     "local",
		Model:      "stub",
		IsLocal:    true,
		TimeoutSec: 5,
	}
	cfg := config.Default(t.TempDir())
	cfg.Routing.Budgets.MaxTokensPerRun = 1234

	runner := NewRunner(gateway, gateway, cfg)
	if len(runner.clients) != 2 {
		t.Fatalf("runner clients = %d, want stage 1 and stage 2", len(runner.clients))
	}
	first, second := runner.clients[0].Tracker(), runner.clients[1].Tracker()
	if first == nil {
		t.Fatal("no ledger was wired: the run has no budget at all")
	}
	if first != second {
		t.Fatal("stage 1 and stage 2 spend separate ledgers, so the run allowance is doubled")
	}
	if tokens, _ := first.Spent(); tokens != 0 {
		t.Fatalf("a fresh run starts with spend: %d", tokens)
	}
}
