package mem

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

// ToolMemorySearch is the MCP tool step 4 of the 设计规格 FR-2 pipeline reads through.
const ToolMemorySearch = "memory_search"

// The remaining steps of the same pipeline. They are named here, next to the one
// step constraints.go already used, so a test can fake a server by tool name without
// spelling the strings again.
const (
	ToolListSpaces         = "list_spaces"
	ToolGetSpaceProfile    = "get_space_profile"
	ToolReadWorkingMemory  = "read_working_memory"
	ToolFindSkills         = "find_skills"
	ToolListCrystals       = "list_crystals"
	ToolListCommunities    = "list_communities"
	ToolFindBridgeNodes    = "find_bridge_nodes"
	ToolQueryByLabels      = "query_by_labels"
	ToolExploreGraph       = "explore_graph"
	ToolMemoryEvolvesChain = "memory_evolves_chain"
)

// ClassificationSupportedHumanRuling is the ruling_provenance classification that
// marks a memory as an explicit human decision. Together with standing_policy it is
// the only thing that can make a constraint Hard (设计规格 FR-2, step 4).
const ClassificationSupportedHumanRuling = "supported_human_ruling"

// ClaimProposed marks a memory that the system drafted but nobody adopted; its
// content must not become a constraint while it is still awaiting a human.
const ClaimProposed = "proposed"

const (
	// constraintUnitTypes is the FR-2 step 4 filter: procedure, decision and learning
	// are the unit types that carry a decision worth honouring.
	constraintUnitTypes = "procedure,decision,learning"
	// constraintLimit is the server's per-call maximum for memory_search (schema
	// maximum 20). A larger value is clamped by the server, not an error.
	constraintLimit = 20
	// defaultConstraintQuery is the recall seed. memory_search with an omitted or
	// empty query answers with zero rows on Nowledge Mem 0.10.123 (verified live:
	// {"limit":20} -> total 0), so recall needs words. The corpus on this machine is
	// Chinese; the terms are the vocabulary a human ruling is phrased in.
	defaultConstraintQuery = "用户偏好 硬性约束 决策 规则 必须 禁止"
)

// Constraint is one memory that survived the step 4 filter and can be cited as a
// local preference. Fields mirror what memory_search actually returns: UnitType is
// empty when the server's result row does not carry one (the MCP transport does not,
// the nmem CLI envelope does), and StandingPolicy is false when the field is absent.
type Constraint struct {
	SpaceID        string
	UnitType       string
	Title          string
	Content        string
	Classification string
	StandingPolicy bool
	SourcePointer  string
	MemoryID       string
}

// Hard reports whether the human, not a model, settled this constraint.
//
// A standing policy or a supported human ruling is a decision the user already made
// and does not want re-litigated; a model's opinion is exactly what the collision
// engine is being asked to produce. Treating an opinion as an equal input would let
// the engine argue its way around the ruling, so Hard entries are a veto: a proposal
// that contradicts one is discarded, not weighed.
func (c Constraint) Hard() bool {
	return c.StandingPolicy || c.Classification == ClassificationSupportedHumanRuling
}

// ConstraintOptions selects what LoadConstraints reads. Spaces are queried one by
// one so a privacy-locked or renamed space cannot poison the others.
type ConstraintOptions struct {
	Spaces          []string
	Days            int
	IncludeProposed bool
	// Query overrides the recall seed. Empty means defaultConstraintQuery.
	Query string
}

func (o ConstraintOptions) query() string {
	if q := strings.TrimSpace(o.Query); q != "" {
		return q
	}
	return defaultConstraintQuery
}

// LoadConstraints reads the step 4 constraint set: memory_search per space, filtering
// out unadopted proposals and promoting human rulings.
//
// A failing space is reported in the second return value ("space <id>: <err>") and
// does not fail the whole load, matching trace.Load's per-source contract: one
// renamed space must not cost the run every other space's constraints. The error is
// reserved for a caller mistake (no client, no spaces). Results are sorted by space
// then memory id so reports and tests are stable regardless of relevance order.
func LoadConstraints(ctx context.Context, c *Client, opts ConstraintOptions) ([]Constraint, []string, error) {
	if c == nil {
		return nil, nil, errors.New("mem: LoadConstraints needs a client")
	}
	if len(opts.Spaces) == 0 {
		return nil, nil, errors.New("mem: LoadConstraints needs at least one space")
	}
	var (
		out      []Constraint
		warnings []string
		seen     = map[string]bool{}
	)
	recordedFrom := ""
	if opts.Days > 0 {
		recordedFrom = time.Now().AddDate(0, 0, -opts.Days).Format("2006-01-02")
	}
	for _, space := range opts.Spaces {
		args := map[string]any{
			"query":     opts.query(),
			"unit_type": constraintUnitTypes,
			"limit":     constraintLimit,
		}
		if space != "" {
			args["space_id"] = space
		}
		if recordedFrom != "" {
			args["recorded_date_from"] = recordedFrom
		}
		rows, err := searchConstraintRows(ctx, c, args)
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("space %s: %v", space, err))
			continue
		}
		for _, row := range rows {
			if row.ClaimStatus == ClaimProposed && !opts.IncludeProposed {
				continue
			}
			id := firstNonEmptyText(row.MemoryID, row.ID)
			key := space + "\x00" + id
			if id != "" && seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, Constraint{
				SpaceID:        space,
				UnitType:       row.UnitType,
				Title:          strings.TrimSpace(row.Title),
				Content:        firstNonEmptyText(row.Content, row.ContentPreview),
				Classification: row.Ruling.Classification,
				StandingPolicy: row.Ruling.StandingPolicy,
				SourcePointer:  constraintPointer(row),
				MemoryID:       id,
			})
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].SpaceID != out[j].SpaceID {
			return out[i].SpaceID < out[j].SpaceID
		}
		return out[i].MemoryID < out[j].MemoryID
	})
	return out, warnings, nil
}

// constraintRow decodes only the fields the constraint pipeline needs. It is a
// struct rather than a map so an absent standing_policy decodes to false — the
// server's silence is "no", never "unknown" — and so a future server field cannot
// silently change behaviour.
type constraintRow struct {
	ID             string `json:"id"`
	MemoryID       string `json:"memory_id"`
	ReferenceURI   string `json:"reference_uri"`
	Title          string `json:"title"`
	Content        string `json:"content"`
	ContentPreview string `json:"content_preview"`
	ClaimStatus    string `json:"claim_status"`
	UnitType       string `json:"unit_type"`
	Ruling         struct {
		Classification string `json:"classification"`
		StandingPolicy bool   `json:"standing_policy"`
	} `json:"ruling_provenance"`
	SourcePointer struct {
		ThreadID     string `json:"thread_id"`
		FirstIndex   int    `json:"first_message_index"`
		LastIndex    int    `json:"last_message_index"`
		MessageCount int    `json:"message_count"`
	} `json:"source_pointer"`
}

// searchConstraintRows reads one space through memory_search and unwraps the text
// envelope the MCP tool returns.
//
// The MCP transport answers with {"results":[...]}; the nmem CLI (and older builds
// of the tool) answer with {"memories":[...]}. Both are accepted, and a reply with
// neither is an error rather than an empty set — silently treating a changed schema
// as "no constraints" would let every ruling be ignored.
func searchConstraintRows(ctx context.Context, c *Client, args map[string]any) ([]constraintRow, error) {
	raw, err := c.CallTool(ctx, ToolMemorySearch, args)
	if err != nil {
		return nil, err
	}
	var envelope struct {
		Result struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"result"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return nil, fmt.Errorf("%s: %w", ToolMemorySearch, err)
	}
	if len(envelope.Result.Content) == 0 {
		return nil, fmt.Errorf("%s returned no content", ToolMemorySearch)
	}
	body := envelope.Result.Content[0].Text
	// RawMessage keeps "key present but null" apart from "key absent": the first is
	// an empty result set, the second is a schema the loader does not understand.
	var reply struct {
		Results  json.RawMessage `json:"results"`
		Memories json.RawMessage `json:"memories"`
	}
	if err := json.Unmarshal([]byte(body), &reply); err != nil {
		return nil, fmt.Errorf("%s: %w", ToolMemorySearch, err)
	}
	rows := reply.Memories
	if len(rows) == 0 {
		rows = reply.Results
	}
	if len(rows) == 0 {
		return nil, fmt.Errorf("%s reply carried neither memories nor results", ToolMemorySearch)
	}
	if string(rows) == "null" {
		return nil, nil
	}
	var out []constraintRow
	if err := json.Unmarshal(rows, &out); err != nil {
		return nil, fmt.Errorf("%s: %w", ToolMemorySearch, err)
	}
	return out, nil
}

// constraintPointer builds the citation the engine quotes back to the user: the
// source thread plus the exact message range, which is what FR-2 step 4 asks for.
// A row without a thread falls back to the memory's own reference URI.
func constraintPointer(row constraintRow) string {
	pointer := row.SourcePointer
	if pointer.ThreadID == "" {
		return row.ReferenceURI
	}
	base := "nowledgemem://thread/" + pointer.ThreadID
	if pointer.FirstIndex == 0 && pointer.LastIndex == 0 {
		return base
	}
	return fmt.Sprintf("%s#%d-%d", base, pointer.FirstIndex, pointer.LastIndex)
}

func firstNonEmptyText(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}
