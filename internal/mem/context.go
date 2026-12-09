package mem

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
)

// This file implements the read half of the five-step context pipeline in
// 设计规格 FR-2: list_spaces, get_space_profile, read_working_memory, find_skills
// and list_crystals. Step 4 (memory_search) lives in constraints.go because that is
// the step whose output becomes a veto; step 5 (thread_search/thread_fetch_messages)
// lives in the trace package because that is where trajectories are normalised.
//
// The split matters: a Space that fails to answer costs only what that call was
// reading. Nothing here can fail a run on its own.

// Space is one Nowledge Mem isolation space as list_spaces reports it.
type Space struct {
	ID          string   `json:"id"`
	Key         string   `json:"key"`
	Name        string   `json:"name"`
	Aliases     []string `json:"aliases"`
	Description string   `json:"description"`
	// Instructions is the Space-level background constraint (设计规格 FR-2 step 1).
	// An empty value means the Space carries none, not that the read failed.
	Instructions string `json:"instructions"`
	// RetrievalMode is the Space's own default ("strict", "spread", …). It governs
	// how a search expands, so it is worth reporting next to the instructions.
	RetrievalMode string `json:"retrieval_mode"`
	// Memories, Threads and HasWorkingMemory are the usage counters list_spaces
	// returns. They are diagnostics: they tell a user whether a Space is genuinely
	// empty or the read failed.
	Memories         int  `json:"memories"`
	Threads          int  `json:"threads"`
	HasWorkingMemory bool `json:"has_working_memory"`
}

// spaceRow mirrors the wire shape of one entry in list_spaces. It is a struct, not a
// map, so a renamed field cannot silently become a zero value that reads as "empty".
type spaceRow struct {
	ID            string   `json:"id"`
	Key           string   `json:"key"`
	Name          string   `json:"name"`
	Aliases       []string `json:"aliases"`
	Description   *string  `json:"description"`
	Instructions  *string  `json:"instructions"`
	RetrievalMode string   `json:"defaultRetrievalMode"`
	Usage         struct {
		Memories         int  `json:"memories"`
		Threads          int  `json:"threads"`
		HasWorkingMemory bool `json:"hasWorkingMemory"`
	} `json:"usage"`
}

// toolEnvelope is the text carrier both list_spaces and get_space_profile use.
type spaceEnvelope struct {
	Spaces []spaceRow `json:"spaces"`
	Space  *spaceRow  `json:"space"`
}

// ListSpaces reads the space inventory (设计规格 FR-2 step 1).
//
// An empty inventory is not an error: a Mem that was never configured answers with
// one ambient space. A transport failure is, because "no spaces" and "could not ask"
// lead to different decisions in the caller.
func ListSpaces(ctx context.Context, c *Client) ([]Space, error) {
	if c == nil {
		return nil, errors.New("mem: ListSpaces needs a client")
	}
	raw, err := c.CallTool(ctx, ToolListSpaces, map[string]any{})
	if err != nil {
		return nil, err
	}
	body, err := toolText(raw, ToolListSpaces)
	if err != nil {
		return nil, err
	}
	var envelope spaceEnvelope
	if err := json.Unmarshal(body, &envelope); err != nil {
		return nil, fmt.Errorf("%s: %w", ToolListSpaces, err)
	}
	out := make([]Space, 0, len(envelope.Spaces))
	for _, row := range envelope.Spaces {
		out = append(out, row.toSpace())
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// SpaceProfile resolves one space by id, key or display name (设计规格 FR-2 step 1).
func SpaceProfile(ctx context.Context, c *Client, ref string) (Space, error) {
	if c == nil {
		return Space{}, errors.New("mem: SpaceProfile needs a client")
	}
	if strings.TrimSpace(ref) == "" {
		return Space{}, errors.New("mem: SpaceProfile needs a space reference")
	}
	raw, err := c.CallTool(ctx, ToolGetSpaceProfile, map[string]any{"space_ref": ref})
	if err != nil {
		return Space{}, err
	}
	body, err := toolText(raw, ToolGetSpaceProfile)
	if err != nil {
		return Space{}, err
	}
	var envelope spaceEnvelope
	if err := json.Unmarshal(body, &envelope); err != nil {
		return Space{}, fmt.Errorf("%s: %w", ToolGetSpaceProfile, err)
	}
	if envelope.Space == nil {
		return Space{}, fmt.Errorf("%s: reply carries no space", ToolGetSpaceProfile)
	}
	return envelope.Space.toSpace(), nil
}

func (row spaceRow) toSpace() Space {
	space := Space{
		ID:               row.ID,
		Key:              row.Key,
		Name:             row.Name,
		Aliases:          row.Aliases,
		RetrievalMode:    row.RetrievalMode,
		Memories:         row.Usage.Memories,
		Threads:          row.Usage.Threads,
		HasWorkingMemory: row.Usage.HasWorkingMemory,
	}
	if row.Description != nil {
		space.Description = *row.Description
	}
	if row.Instructions != nil {
		space.Instructions = *row.Instructions
	}
	return space
}

// WorkingMemory is one daily briefing (设计规格 FR-2 step 2).
type WorkingMemory struct {
	SpaceID   string `json:"space_id"`
	Date      string `json:"date"`
	Exists    bool   `json:"exists"`
	Content   string `json:"content"`
	UpdatedAt string `json:"updated_at,omitempty"`
}

// ReadWorkingMemory pulls the briefing for a date (empty = today).
//
// A non-existent briefing is a normal answer — a fresh Space has none — so it is
// returned with Exists=false and a nil error. Only a transport or decode failure is
// an error, because those are the cases where "no briefing" would be a lie.
func ReadWorkingMemory(ctx context.Context, c *Client, spaceID, date string) (WorkingMemory, error) {
	if c == nil {
		return WorkingMemory{}, errors.New("mem: ReadWorkingMemory needs a client")
	}
	args := map[string]any{}
	if spaceID != "" {
		args["space_id"] = spaceID
	}
	if date != "" {
		args["date"] = date
	}
	raw, err := c.CallTool(ctx, ToolReadWorkingMemory, args)
	if err != nil {
		return WorkingMemory{}, err
	}
	body, err := toolText(raw, ToolReadWorkingMemory)
	if err != nil {
		return WorkingMemory{}, err
	}
	var reply struct {
		Exists    bool   `json:"exists"`
		Content   string `json:"content"`
		Date      string `json:"date"`
		UpdatedAt string `json:"updated_at"`
	}
	if err := json.Unmarshal(body, &reply); err != nil {
		return WorkingMemory{}, fmt.Errorf("%s: %w", ToolReadWorkingMemory, err)
	}
	return WorkingMemory{
		SpaceID:   spaceID,
		Date:      reply.Date,
		Exists:    reply.Exists,
		Content:   reply.Content,
		UpdatedAt: reply.UpdatedAt,
	}, nil
}

// SkillMatch is one result of find_skills (设计规格 FR-2 step 3).
type SkillMatch struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Title       string   `json:"title"`
	Description string   `json:"description"`
	Triggers    []string `json:"triggers"`
	Score       float64  `json:"score"`
}

// FindSkills asks Mem which of its own compiled skills match a task description
// (设计规格 FR-2 step 3: 获取 Mem 内现存活跃 Skills 作为本地基准).
//
// These are the skills Mem learned from the same transcripts Memory Collider reads, so a
// collision that would duplicate one is worth refusing. A query is required by the
// server; an empty one is a caller bug, not an empty result.
func FindSkills(ctx context.Context, c *Client, query string, limit int) ([]SkillMatch, error) {
	if c == nil {
		return nil, errors.New("mem: FindSkills needs a client")
	}
	if strings.TrimSpace(query) == "" {
		return nil, errors.New("mem: FindSkills needs a query")
	}
	args := map[string]any{"query": query}
	if limit > 0 {
		args["limit"] = limit
	}
	raw, err := c.CallTool(ctx, ToolFindSkills, args)
	if err != nil {
		return nil, err
	}
	body, err := toolText(raw, ToolFindSkills)
	if err != nil {
		return nil, err
	}
	var reply struct {
		Matches []SkillMatch `json:"matches"`
	}
	if err := json.Unmarshal(body, &reply); err != nil {
		return nil, fmt.Errorf("%s: %w", ToolFindSkills, err)
	}
	return reply.Matches, nil
}

// CrystalSource is one provenance pointer attached to a knowledge crystal.
type CrystalSource struct {
	ID             string  `json:"id"`
	Title          string  `json:"title,omitempty"`
	Weight         float64 `json:"weight,omitempty"`
	Classification string  `json:"classification,omitempty"`
	StandingPolicy bool    `json:"standing_policy,omitempty"`
}

// Crystal is one retained knowledge crystal (设计规格 FR-2 step 4 & v0.6 graph adapter).
type Crystal struct {
	ID          string          `json:"id"`
	Title       string          `json:"title"`
	SpaceID     string          `json:"space_id"`
	Body        string          `json:"body"`
	UnitType    string          `json:"unit_type,omitempty"`
	Importance  float64         `json:"importance,omitempty"`
	SourceCount int             `json:"source_count,omitempty"`
	CreatedAt   string          `json:"created_at,omitempty"`
	Sources     []CrystalSource `json:"sources,omitempty"`
	Archived    bool            `json:"archived"`
}

// ListCrystals reads retained knowledge crystals for a space (设计规格 FR-2 step 4).
func ListCrystals(ctx context.Context, c *Client, spaceID string, limit int) ([]Crystal, error) {
	if c == nil {
		return nil, errors.New("mem: ListCrystals needs a client")
	}
	scoped := c.WithSpace(spaceID)
	args := map[string]any{}
	if spaceID != "" {
		args["space_id"] = spaceID
	}
	if limit > 0 {
		args["limit"] = limit
	}
	raw, err := scoped.CallTool(ctx, ToolListCrystals, args)
	if err != nil {
		return nil, err
	}
	body, err := toolText(raw, ToolListCrystals)
	if err != nil {
		return nil, err
	}
	var reply struct {
		Crystals []struct {
			ID             string  `json:"id"`
			Title          string  `json:"title"`
			SpaceID        string  `json:"space_id"`
			Body           string  `json:"body"`
			Content        string  `json:"content"`
			ContentPreview string  `json:"content_preview"`
			UnitType       string  `json:"unit_type"`
			Importance     float64 `json:"importance"`
			SourceCount    int     `json:"source_count"`
			CreatedAt      string  `json:"created_at"`
			Archived       bool    `json:"archived"`
			Sources        []struct {
				ID               string  `json:"id"`
				Title            string  `json:"title"`
				Weight           float64 `json:"weight"`
				RulingProvenance *struct {
					Classification string `json:"classification"`
					StandingPolicy bool   `json:"standing_policy"`
				} `json:"ruling_provenance"`
			} `json:"sources"`
		} `json:"crystals"`
	}
	if err := json.Unmarshal(body, &reply); err != nil {
		return nil, fmt.Errorf("%s: %w", ToolListCrystals, err)
	}
	out := make([]Crystal, 0, len(reply.Crystals))
	for _, row := range reply.Crystals {
		text := strings.TrimSpace(row.Body)
		if text == "" {
			text = strings.TrimSpace(row.Content)
		}
		if text == "" {
			text = strings.TrimSpace(row.ContentPreview)
		}
		sources := make([]CrystalSource, 0, len(row.Sources))
		for _, src := range row.Sources {
			entry := CrystalSource{
				ID:     src.ID,
				Title:  src.Title,
				Weight: src.Weight,
			}
			if src.RulingProvenance != nil {
				entry.Classification = src.RulingProvenance.Classification
				entry.StandingPolicy = src.RulingProvenance.StandingPolicy
			}
			sources = append(sources, entry)
		}
		out = append(out, Crystal{
			ID:          row.ID,
			Title:       row.Title,
			SpaceID:     row.SpaceID,
			Body:        text,
			UnitType:    row.UnitType,
			Importance:  row.Importance,
			SourceCount: row.SourceCount,
			CreatedAt:   row.CreatedAt,
			Sources:     sources,
			Archived:    row.Archived,
		})
	}
	return out, nil
}

// toolText unwraps the MCP text envelope into the JSON body the tool actually sent.
//
// Every tool answers {"content":[{"text":"<json>"}]} inside the JSON-RPC result, so a
// decoder that read the outer object would see only the carrier. The named tool makes
// the error say which read failed.
func toolText(raw json.RawMessage, tool string) (json.RawMessage, error) {
	var envelope struct {
		Result struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"result"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return nil, fmt.Errorf("%s: %w", tool, err)
	}
	text := ""
	for _, block := range envelope.Result.Content {
		text += block.Text
	}
	if strings.TrimSpace(text) == "" {
		return nil, fmt.Errorf("%s: reply carries no text", tool)
	}
	return json.RawMessage(text), nil
}

// Pipeline is the whole read side of 设计规格 FR-2 as one value: who the user is in
// this Space, what they are working on, what skills Mem already compiled, what it
// retained, and which rulings are in force.
//
// It exists so a caller can read the context once and pass it around, and so a test
// can construct a pipeline result without a server. Every field is optional: a
// failure in one read is reported in Warnings and leaves that field empty rather than
// failing the lot, because a Mem outage must not cost the local findings.
type Pipeline struct {
	Space       Space
	Briefing    WorkingMemory
	Skills      []SkillMatch
	Crystals    []Crystal
	Communities []Community
	Rulings     []Constraint
	Warnings    []string
}

// ReadPipeline runs steps 1–3 and 4 for one space.
//
// query seeds find_skills and defaults to defaultConstraintQuery when empty, so a
// caller with no friction text yet still gets the user's most relevant compiled
// skills instead of an error.
func ReadPipeline(ctx context.Context, c *Client, spaceID, query string, days int) Pipeline {
	pipeline := Pipeline{}
	if c == nil {
		pipeline.Warnings = append(pipeline.Warnings, "no client: the Mem read pipeline was skipped")
		return pipeline
	}
	if strings.TrimSpace(query) == "" {
		query = defaultConstraintQuery
	}
	profile, err := SpaceProfile(ctx, c, spaceID)
	if err != nil {
		// Stop after a failed profile read: the remaining calls would fail the same
		// way and bury the first, more informative error.
		pipeline.Warnings = append(pipeline.Warnings, fmt.Sprintf("space %s: %v", spaceID, err))
		return pipeline
	}
	pipeline.Space = profile
	if profile.HasWorkingMemory {
		memory, err := ReadWorkingMemory(ctx, c, profile.ID, "")
		if err != nil {
			pipeline.Warnings = append(pipeline.Warnings, fmt.Sprintf("working memory: %v", err))
		} else if memory.Exists {
			pipeline.Briefing = memory
		}
	}
	if matches, err := FindSkills(ctx, c, query, 5); err != nil {
		pipeline.Warnings = append(pipeline.Warnings, fmt.Sprintf("find_skills: %v", err))
	} else {
		pipeline.Skills = matches
	}
	if crystals, err := ListCrystals(ctx, c, profile.ID, 5); err != nil {
		pipeline.Warnings = append(pipeline.Warnings, fmt.Sprintf("list_crystals: %v", err))
	} else {
		for _, crystal := range crystals {
			if !crystal.Archived {
				pipeline.Crystals = append(pipeline.Crystals, crystal)
			}
		}
	}
	if communities, err := ListCommunities(ctx, c, profile.ID, 5); err != nil {
		pipeline.Warnings = append(pipeline.Warnings, fmt.Sprintf("list_communities: %v", err))
	} else {
		pipeline.Communities = communities
	}
	rulings, warnings, err := LoadConstraints(ctx, c, ConstraintOptions{Spaces: []string{profile.ID}, Days: days})
	if err != nil {
		pipeline.Warnings = append(pipeline.Warnings, fmt.Sprintf("constraints: %v", err))
	}
	pipeline.Warnings = append(pipeline.Warnings, warnings...)
	for _, ruling := range rulings {
		if ruling.Hard() {
			pipeline.Rulings = append(pipeline.Rulings, ruling)
		}
	}
	return pipeline
}
