package collide

import (
	"strings"
	"testing"

	"github.com/johnwangggg/memory-collider/internal/config"
	"github.com/johnwangggg/memory-collider/internal/skill"
	"github.com/johnwangggg/memory-collider/internal/trace"
)

func remoteGateway(input, output float64) config.Gateway {
	return config.Gateway{Provider: "openai_compatible", BaseURL: "https://api.example.com/v1", Model: "m", APIKey: "${K}", PricingPer1M: config.Pricing{Input: input, Output: output}}
}

func localGateway() config.Gateway {
	return config.Gateway{Provider: "openai_compatible", BaseURL: "http://127.0.0.1:8080/v1", Model: "local-model", IsLocal: true}
}

func pricedCatalog() []skill.Skill {
	return []skill.Skill{{Name: "systematic-debugging", Description: "debug", Base: "# Systematic Debugging\n" + repeat("rule line\n", 40)}}
}

func repeat(text string, times int) string {
	out := ""
	for i := 0; i < times; i++ {
		out += text
	}
	return out
}

func TestPreflightPricesBothStagesWithoutCallingThem(t *testing.T) {
	estimate, err := Preflight(
		[]trace.Thread{evidenceThread()}, pricedCatalog(), Defaults(), nil,
		remoteGateway(3, 15), remoteGateway(3, 15), nil,
	)
	if err != nil {
		t.Fatalf("Preflight: %v", err)
	}
	if estimate.Selected != 1 || estimate.Screened != 1 {
		t.Fatalf("funnel = %d/%d", estimate.Selected, estimate.Screened)
	}
	if estimate.Stage1.InTokens == 0 || estimate.Stage1.TotalUSD == 0 {
		t.Fatalf("stage 1 not priced: %+v", estimate.Stage1)
	}
	if estimate.Stage2.TotalUSD == 0 || !estimate.Stage2.UpperBound {
		t.Fatalf("stage 2 must be priced as a bound: %+v", estimate.Stage2)
	}
	if estimate.Total.InTokens != estimate.Stage1.InTokens+estimate.Stage2.InTokens {
		t.Fatalf("total does not add up: %+v", estimate.Total)
	}
	if estimate.Total.TotalUSD <= estimate.Stage1.TotalUSD {
		t.Fatalf("total must exceed stage 1 alone: %+v", estimate.Total)
	}
	if !estimate.Stage1.CostKnown || !estimate.Stage2.CostKnown || !estimate.Total.CostKnown {
		t.Fatalf("priced remote stages must have known dollar estimates: %+v", estimate)
	}
}

func TestPreflightWithACheckpointPricesStage2Only(t *testing.T) {
	known := []Cluster{{ClusterID: "fc_001", FrictionCategory: "tool_error_loop", Summary: "loop", Evidences: []Evidence{{ThreadID: "t1", VerbatimQuote: "make: *** [all] Error 2"}}}}
	estimate, err := Preflight(
		[]trace.Thread{evidenceThread()}, pricedCatalog(), Defaults(), nil,
		remoteGateway(3, 15), remoteGateway(3, 15), known,
	)
	if err != nil {
		t.Fatalf("Preflight: %v", err)
	}
	if estimate.Stage1.InTokens != 0 || estimate.Stage1.OutTokens != 0 || estimate.Stage1.TotalUSD != 0 || !estimate.Stage1.CostKnown {
		t.Fatalf("a reviewed checkpoint must not be priced again: %+v", estimate.Stage1)
	}
	if estimate.Stage2.InTokens == 0 {
		t.Fatalf("stage 2 must still be priced: %+v", estimate.Stage2)
	}
}

// A dry run must not quote a price for a transmission the lock forbids. The
// dropped clusters leave the bill and the note says how many, because a smaller
// number with no explanation reads as a cheaper run rather than a quieter one.
func TestPreflightDropsWithheldClustersFromTheBill(t *testing.T) {
	known := []Cluster{
		{ClusterID: "fc_locked", ProjectHint: "/Users/dev/client-work", FrictionCategory: "tool_error_loop", Summary: "loop", Evidences: []Evidence{{ThreadID: "t1", VerbatimQuote: "make: *** [all] Error 2"}}},
		{ClusterID: "fc_open", ProjectHint: "/Users/dev/oss-work", FrictionCategory: "tool_error_loop", Summary: "loop", Evidences: []Evidence{{ThreadID: "t1", VerbatimQuote: "make: *** [all] Error 2"}}},
	}
	opts := Defaults()
	opts.WithheldProjects = map[string]bool{"/Users/dev/client-work": true}
	lockedEstimate, err := Preflight(
		[]trace.Thread{evidenceThread()}, pricedCatalog(), opts, nil,
		remoteGateway(3, 15), remoteGateway(3, 15), known,
	)
	if err != nil {
		t.Fatalf("Preflight: %v", err)
	}
	openEstimate, err := Preflight(
		[]trace.Thread{evidenceThread()}, pricedCatalog(), Defaults(), nil,
		remoteGateway(3, 15), remoteGateway(3, 15), known,
	)
	if err != nil {
		t.Fatalf("Preflight: %v", err)
	}
	if lockedEstimate.Stage2.InTokens >= openEstimate.Stage2.InTokens {
		t.Fatalf("the withheld cluster is still on the bill: %d vs %d",
			lockedEstimate.Stage2.InTokens, openEstimate.Stage2.InTokens)
	}
	noted := false
	for _, note := range lockedEstimate.Notes {
		if strings.Contains(note, "privacy:") && strings.Contains(note, "1 cluster(s)") {
			noted = true
		}
	}
	if !noted {
		t.Fatalf("a smaller bill without a reason reads as a cheaper run: %v", lockedEstimate.Notes)
	}
}

func TestPreflightReportsLocalGatewaysAsFree(t *testing.T) {
	estimate, err := Preflight(
		[]trace.Thread{evidenceThread()}, pricedCatalog(), Defaults(), nil,
		localGateway(), localGateway(), nil,
	)
	if err != nil {
		t.Fatalf("Preflight: %v", err)
	}
	if !estimate.Local || estimate.Total.TotalUSD != 0 || !estimate.Total.CostKnown {
		t.Fatalf("local gateways must have a known zero-dollar figure: %+v", estimate)
	}
	if estimate.Total.InTokens == 0 {
		t.Fatalf("token counts are meaningful even when the money is not: %+v", estimate.Total)
	}
}

func TestPreflightSaysNothingWillBeSentWhenNothingQualifies(t *testing.T) {
	clean := trace.Thread{ID: "clean", Source: "omp", Messages: []trace.Message{
		{Index: 0, Role: "user", Content: "show me the file list"},
		{Index: 1, Role: "assistant", Content: "here it is"},
	}}
	estimate, err := Preflight([]trace.Thread{clean}, pricedCatalog(), Defaults(), nil, remoteGateway(3, 15), remoteGateway(3, 15), nil)
	if err != nil {
		t.Fatalf("Preflight: %v", err)
	}
	if estimate.Selected != 0 || len(estimate.Notes) == 0 {
		t.Fatalf("a clean run must say so up front: %+v", estimate)
	}
	if estimate.Total.TotalUSD != 0 || !estimate.Total.CostKnown {
		t.Fatalf("nothing sent must have a known zero cost: %+v", estimate.Total)
	}
}

func TestPreflightMarksUnpricedRemoteCostAsUnknown(t *testing.T) {
	unpriced := remoteGateway(0, 0)
	estimate, err := Preflight(
		[]trace.Thread{evidenceThread()}, pricedCatalog(), Defaults(), nil,
		unpriced, unpriced, nil,
	)
	if err != nil {
		t.Fatalf("Preflight: %v", err)
	}
	if estimate.Stage1.CostKnown || estimate.Stage2.CostKnown || estimate.Total.CostKnown {
		t.Fatalf("unpriced remote stages must not present zero dollars as an estimate: %+v", estimate)
	}
	found := false
	for _, note := range estimate.Notes {
		if strings.Contains(note, "pricing_per_1m") && strings.Contains(note, "dollar cost is unknown") {
			found = true
		}
	}
	if !found {
		t.Fatalf("missing pricing must be disclosed in the notes: %v", estimate.Notes)
	}
}

func TestPreflightTotalCostIsUnknownWhenOnlyOneStageIsPriced(t *testing.T) {
	estimate, err := Preflight(
		[]trace.Thread{evidenceThread()}, pricedCatalog(), Defaults(), nil,
		remoteGateway(3, 15), remoteGateway(0, 0), nil,
	)
	if err != nil {
		t.Fatalf("Preflight: %v", err)
	}
	if !estimate.Stage1.CostKnown || estimate.Stage2.CostKnown || estimate.Total.CostKnown {
		t.Fatalf("mixed pricing must make only the total unknown: %+v", estimate)
	}
	if estimate.Total.TotalUSD != estimate.Stage1.TotalUSD {
		t.Fatalf("the priced stage must still be disclosed as the known portion: %+v", estimate.Total)
	}
}

func TestPreflightKeepsTheCallersOptionsWhenDefaultsAreFilled(t *testing.T) {
	// Filling the missing defaults used to mean replacing the whole Options value
	// with Defaults(), which silently priced top_k=3 no matter what the caller
	// asked for. The dry run must estimate the payload the real run would send.
	estimate, err := Preflight(
		[]trace.Thread{evidenceThread()}, pricedCatalog(),
		Options{TopK: 1, MaxTraces: 1, MaxSkillTokens: 500},
		nil, remoteGateway(3, 15), remoteGateway(3, 15), nil,
	)
	if err != nil {
		t.Fatalf("Preflight: %v", err)
	}
	want := "top_k=1"
	found := false
	for _, note := range estimate.Notes {
		if strings.Contains(note, want) {
			found = true
		}
	}
	if !found {
		t.Fatalf("Preflight replaced the caller's top_k: %v", estimate.Notes)
	}
}
