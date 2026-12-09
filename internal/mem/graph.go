package mem

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/johnwangggg/memory-collider/internal/redact"
)

// Graph-first read-only MCP methods for Nowledge Mem (v0.6 P0).
//
// Memory Collider does not maintain a competing graph database. Instead it consumes
// Nowledge Mem's higher-order graph abstractions (communities, crystals, bridge nodes,
// label queries, bounded neighborhoods, and EVOLVES chains) through space-scoped
// read-only MCP calls, degrading explicitly whenever an older Mem server lacks one of
// the tools.

const (
	defaultCommunityLimit = 20
	maxCommunityLimit     = 50
	defaultCrystalLimit   = 20
	maxCrystalLimit       = 100
	defaultBridgeLimit    = 10
	maxBridgeLimit        = 30
	defaultLabelLimit     = 20
	maxLabelLimit         = 50
	maxLabelFilterCount   = 5
	defaultExploreDepth   = 1
	maxExploreDepth       = 3
	defaultExploreLimit   = 15
	maxExploreLimit       = 50
	defaultEvolvesDepth   = 10
	maxEvolvesDepth       = 50
)

// Community is one Louvain knowledge community reported by list_communities.
type Community struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Summary     string   `json:"summary"`
	MemberCount int      `json:"member_count"`
	KeyMembers  []string `json:"key_members,omitempty"`
}

// BridgeNode is an entity connecting multiple communities reported by find_bridge_nodes.
type BridgeNode struct {
	ID                 string  `json:"id"`
	Name               string  `json:"name"`
	CommunityID        string  `json:"community_id,omitempty"`
	CommunitiesBridged int     `json:"communities_bridged"`
	BridgeStrength     float64 `json:"bridge_strength,omitempty"`
}

// LabeledNode is one memory, entity or source returned by query_by_labels.
type LabeledNode struct {
	ID           string  `json:"id"`
	Label        string  `json:"label"`
	Type         string  `json:"type"`
	Importance   float64 `json:"importance,omitempty"`
	MatchedLabel string  `json:"matched_label,omitempty"`
}

// GraphNode is one node returned by explore_graph.
type GraphNode struct {
	ID          string  `json:"id"`
	Label       string  `json:"label"`
	Type        string  `json:"type"`
	Content     string  `json:"content,omitempty"`
	Importance  float64 `json:"importance,omitempty"`
	CommunityID string  `json:"community_id,omitempty"`
	CreatedAt   string  `json:"created_at,omitempty"`
}

// GraphEdge is one relationship edge returned by explore_graph.
type GraphEdge struct {
	ID              string  `json:"id"`
	Source          string  `json:"source"`
	Target          string  `json:"target"`
	Type            string  `json:"type"`
	Label           string  `json:"label,omitempty"`
	ContentRelation string  `json:"content_relation,omitempty"`
	Confidence      float64 `json:"confidence,omitempty"`
}

// GraphNeighborhood is the bounded subgraph returned by explore_graph.
type GraphNeighborhood struct {
	Nodes []GraphNode `json:"nodes"`
	Edges []GraphEdge `json:"edges"`
}

// EvolvesEntry is one step along a memory's EVOLVES version chain.
type EvolvesEntry struct {
	ID               string  `json:"id"`
	Title            string  `json:"title"`
	ContentPreview   string  `json:"content_preview,omitempty"`
	RelationToNext   string  `json:"relation_to_next,omitempty"`
	RelationFromPrev string  `json:"relation_from_prev,omitempty"`
	Confidence       float64 `json:"confidence,omitempty"`
	IsLatest         bool    `json:"is_latest"`
	UnitType         string  `json:"unit_type,omitempty"`
	ClaimStatus      string  `json:"claim_status,omitempty"`
}

// EvolvesChain is the ordered (oldest -> newest) version history of one memory.
type EvolvesChain struct {
	MemoryID    string         `json:"memory_id"`
	ChainLength int            `json:"chain_length"`
	Position    int            `json:"position"`
	Chain       []EvolvesEntry `json:"chain"`
}

// GraphSnapshotOptions bounds a single ReadGraphSnapshot call.
type GraphSnapshotOptions struct {
	SpaceID                 string
	CommunityLimit          int
	CrystalLimit            int
	BridgeLimit             int
	Labels                  []string
	LabelNodeType           string
	LabelLimit              int
	IncludeArchivedCrystals bool
}

// GraphSnapshot is the structured, space-scoped graph context read from Nowledge Mem.
// When an older server lacks one or more graph tools, Degraded is true and both
// UnsupportedTools and Warnings explain exactly what was skipped — never a silent
// zero-data success.
type GraphSnapshot struct {
	SpaceID          string        `json:"space_id"`
	Communities      []Community   `json:"communities"`
	Crystals         []Crystal     `json:"crystals"`
	Bridges          []BridgeNode  `json:"bridges"`
	LabeledNodes     []LabeledNode `json:"labeled_nodes,omitempty"`
	Degraded         bool          `json:"degraded"`
	UnsupportedTools []string      `json:"unsupported_tools,omitempty"`
	Warnings         []string      `json:"warnings,omitempty"`
}

// ListCommunities reads Louvain knowledge communities for one space.
func ListCommunities(ctx context.Context, c *Client, spaceID string, limit int) ([]Community, error) {
	if c == nil {
		return nil, errors.New("mem: ListCommunities needs a client")
	}
	limit = clampInt(limit, defaultCommunityLimit, 1, maxCommunityLimit)
	raw, err := c.WithSpace(spaceID).CallTool(ctx, ToolListCommunities, map[string]any{"limit": limit})
	if err != nil {
		return nil, err
	}
	body, err := toolText(raw, ToolListCommunities)
	if err != nil {
		return nil, err
	}
	var reply struct {
		Communities []struct {
			ID          flexString `json:"id"`
			Name        string     `json:"name"`
			Summary     string     `json:"summary"`
			MemberCount int        `json:"member_count"`
			KeyMembers  []string   `json:"key_members"`
			Members     []string   `json:"members"`
		} `json:"communities"`
	}
	if err := json.Unmarshal(body, &reply); err != nil {
		return nil, fmt.Errorf("%s: %w", ToolListCommunities, err)
	}
	out := make([]Community, 0, len(reply.Communities))
	for _, row := range reply.Communities {
		keyMembers := row.KeyMembers
		if len(keyMembers) == 0 && len(row.Members) > 0 {
			keyMembers = row.Members
		}
		out = append(out, Community{
			ID:          strings.TrimSpace(string(row.ID)),
			Name:        strings.TrimSpace(row.Name),
			Summary:     strings.TrimSpace(row.Summary),
			MemberCount: row.MemberCount,
			KeyMembers:  keyMembers,
		})
	}
	return out, nil
}

// FindBridgeNodes reads cross-community bridge entities for one space.
func FindBridgeNodes(ctx context.Context, c *Client, spaceID string, communityIDs []int, limit int) ([]BridgeNode, error) {
	if c == nil {
		return nil, errors.New("mem: FindBridgeNodes needs a client")
	}
	limit = clampInt(limit, defaultBridgeLimit, 1, maxBridgeLimit)
	args := map[string]any{"limit": limit}
	if len(communityIDs) > 0 {
		if len(communityIDs) > 10 {
			communityIDs = communityIDs[:10]
		}
		args["community_ids"] = communityIDs
	}
	raw, err := c.WithSpace(spaceID).CallTool(ctx, ToolFindBridgeNodes, args)
	if err != nil {
		return nil, err
	}
	body, err := toolText(raw, ToolFindBridgeNodes)
	if err != nil {
		return nil, err
	}
	var reply struct {
		Bridges []struct {
			ID                 flexString `json:"id"`
			Name               string     `json:"name"`
			CommunityID        flexString `json:"community_id"`
			CommunitiesBridged int        `json:"communities_bridged"`
			BridgeStrength     float64    `json:"bridge_strength"`
		} `json:"bridges"`
	}
	if err := json.Unmarshal(body, &reply); err != nil {
		return nil, fmt.Errorf("%s: %w", ToolFindBridgeNodes, err)
	}
	out := make([]BridgeNode, 0, len(reply.Bridges))
	for _, row := range reply.Bridges {
		out = append(out, BridgeNode{
			ID:                 strings.TrimSpace(string(row.ID)),
			Name:               strings.TrimSpace(row.Name),
			CommunityID:        strings.TrimSpace(string(row.CommunityID)),
			CommunitiesBridged: row.CommunitiesBridged,
			BridgeStrength:     row.BridgeStrength,
		})
	}
	return out, nil
}

// QueryByLabels reads memories, entities, or sources carrying any of the given labels.
func QueryByLabels(ctx context.Context, c *Client, spaceID string, labels []string, nodeType string, limit int) ([]LabeledNode, error) {
	if c == nil {
		return nil, errors.New("mem: QueryByLabels needs a client")
	}
	cleanLabels := make([]string, 0, len(labels))
	for _, label := range labels {
		if trimmed := strings.TrimSpace(label); trimmed != "" {
			cleanLabels = append(cleanLabels, trimmed)
			if len(cleanLabels) == maxLabelFilterCount {
				break
			}
		}
	}
	if len(cleanLabels) == 0 {
		return nil, errors.New("mem: QueryByLabels requires at least one label")
	}
	limit = clampInt(limit, defaultLabelLimit, 1, maxLabelLimit)
	args := map[string]any{
		"labels": cleanLabels,
		"limit":  limit,
	}
	if trimmed := strings.TrimSpace(nodeType); trimmed != "" {
		args["node_type"] = trimmed
	}
	raw, err := c.WithSpace(spaceID).CallTool(ctx, ToolQueryByLabels, args)
	if err != nil {
		return nil, err
	}
	body, err := toolText(raw, ToolQueryByLabels)
	if err != nil {
		return nil, err
	}
	var reply struct {
		Nodes []struct {
			ID           flexString `json:"id"`
			Label        string     `json:"label"`
			Type         string     `json:"type"`
			Importance   float64    `json:"importance"`
			MatchedLabel string     `json:"matched_label"`
		} `json:"nodes"`
	}
	if err := json.Unmarshal(body, &reply); err != nil {
		return nil, fmt.Errorf("%s: %w", ToolQueryByLabels, err)
	}
	out := make([]LabeledNode, 0, len(reply.Nodes))
	for _, row := range reply.Nodes {
		out = append(out, LabeledNode{
			ID:           strings.TrimSpace(string(row.ID)),
			Label:        strings.TrimSpace(row.Label),
			Type:         strings.TrimSpace(row.Type),
			Importance:   row.Importance,
			MatchedLabel: strings.TrimSpace(row.MatchedLabel),
		})
	}
	return out, nil
}

// ExploreGraph reads the bounded knowledge-graph neighborhood around one or more memory IDs.
func ExploreGraph(ctx context.Context, c *Client, spaceID string, memoryIDs []string, depth, limit int) (GraphNeighborhood, error) {
	if c == nil {
		return GraphNeighborhood{}, errors.New("mem: ExploreGraph needs a client")
	}
	cleanIDs := make([]string, 0, len(memoryIDs))
	for _, id := range memoryIDs {
		if trimmed := strings.TrimSpace(id); trimmed != "" {
			cleanIDs = append(cleanIDs, trimmed)
		}
	}
	if len(cleanIDs) == 0 {
		return GraphNeighborhood{}, errors.New("mem: ExploreGraph requires at least one memory_id")
	}
	depth = clampInt(depth, defaultExploreDepth, 1, maxExploreDepth)
	limit = clampInt(limit, defaultExploreLimit, 1, maxExploreLimit)
	args := map[string]any{
		"memory_ids": strings.Join(cleanIDs, ","),
		"depth":      depth,
		"limit":      limit,
	}
	raw, err := c.WithSpace(spaceID).CallTool(ctx, ToolExploreGraph, args)
	if err != nil {
		return GraphNeighborhood{}, err
	}
	body, err := toolText(raw, ToolExploreGraph)
	if err != nil {
		return GraphNeighborhood{}, err
	}
	var reply struct {
		Nodes []struct {
			ID          flexString `json:"id"`
			Label       string     `json:"label"`
			Type        string     `json:"type"`
			Content     string     `json:"content"`
			Importance  float64    `json:"importance"`
			CommunityID flexString `json:"community_id"`
			Community   flexString `json:"community"`
			CreatedAt   string     `json:"created_at"`
		} `json:"nodes"`
		Edges []struct {
			ID       flexString `json:"id"`
			Source   flexString `json:"source"`
			Target   flexString `json:"target"`
			Type     string     `json:"type"`
			EdgeType string     `json:"edge_type"`
			Label    *string    `json:"label"`
			Metadata *struct {
				ContentRelation string  `json:"content_relation"`
				Confidence      float64 `json:"confidence"`
			} `json:"metadata"`
		} `json:"edges"`
	}
	if err := json.Unmarshal(body, &reply); err != nil {
		return GraphNeighborhood{}, fmt.Errorf("%s: %w", ToolExploreGraph, err)
	}
	out := GraphNeighborhood{
		Nodes: make([]GraphNode, 0, len(reply.Nodes)),
		Edges: make([]GraphEdge, 0, len(reply.Edges)),
	}
	for _, row := range reply.Nodes {
		commID := strings.TrimSpace(string(row.CommunityID))
		if commID == "" {
			commID = strings.TrimSpace(string(row.Community))
		}
		out.Nodes = append(out.Nodes, GraphNode{
			ID:          strings.TrimSpace(string(row.ID)),
			Label:       strings.TrimSpace(row.Label),
			Type:        strings.TrimSpace(row.Type),
			Content:     strings.TrimSpace(row.Content),
			Importance:  row.Importance,
			CommunityID: commID,
			CreatedAt:   row.CreatedAt,
		})
	}
	for _, row := range reply.Edges {
		edgeType := strings.TrimSpace(row.Type)
		if edgeType == "" {
			edgeType = strings.TrimSpace(row.EdgeType)
		}
		edge := GraphEdge{
			ID:     strings.TrimSpace(string(row.ID)),
			Source: strings.TrimSpace(string(row.Source)),
			Target: strings.TrimSpace(string(row.Target)),
			Type:   edgeType,
		}
		if row.Label != nil {
			edge.Label = strings.TrimSpace(*row.Label)
		}
		if row.Metadata != nil {
			edge.ContentRelation = row.Metadata.ContentRelation
			edge.Confidence = row.Metadata.Confidence
		}
		out.Edges = append(out.Edges, edge)
	}
	return out, nil
}

// MemoryEvolvesChain reads the ordered EVOLVES version history for one memory.
func MemoryEvolvesChain(ctx context.Context, c *Client, spaceID, memoryID string, maxDepth int) (EvolvesChain, error) {
	if c == nil {
		return EvolvesChain{}, errors.New("mem: MemoryEvolvesChain needs a client")
	}
	memoryID = strings.TrimSpace(memoryID)
	if memoryID == "" {
		return EvolvesChain{}, errors.New("mem: MemoryEvolvesChain requires memory_id")
	}
	maxDepth = clampInt(maxDepth, defaultEvolvesDepth, 1, maxEvolvesDepth)
	args := map[string]any{
		"memory_id": memoryID,
		"max_depth": maxDepth,
	}
	raw, err := c.WithSpace(spaceID).CallTool(ctx, ToolMemoryEvolvesChain, args)
	if err != nil {
		return EvolvesChain{}, err
	}
	body, err := toolText(raw, ToolMemoryEvolvesChain)
	if err != nil {
		return EvolvesChain{}, err
	}
	var reply struct {
		MemoryID    string `json:"memory_id"`
		ChainLength int    `json:"chain_length"`
		Position    int    `json:"position"`
		Chain       []struct {
			ID               flexString `json:"id"`
			Title            string     `json:"title"`
			ContentPreview   string     `json:"content_preview"`
			Body             string     `json:"body"`
			RelationToNext   *string    `json:"relation_to_next"`
			RelationFromPrev *string    `json:"relation_from_prev"`
			Confidence       float64    `json:"confidence"`
			IsLatest         bool       `json:"is_latest"`
			UnitType         string     `json:"unit_type"`
			ClaimStatus      *string    `json:"claim_status"`
		} `json:"chain"`
	}
	if err := json.Unmarshal(body, &reply); err != nil {
		return EvolvesChain{}, fmt.Errorf("%s: %w", ToolMemoryEvolvesChain, err)
	}
	out := EvolvesChain{
		MemoryID:    reply.MemoryID,
		ChainLength: reply.ChainLength,
		Position:    reply.Position,
		Chain:       make([]EvolvesEntry, 0, len(reply.Chain)),
	}
	if out.MemoryID == "" {
		out.MemoryID = memoryID
	}
	for _, row := range reply.Chain {
		preview := strings.TrimSpace(row.ContentPreview)
		if preview == "" {
			preview = strings.TrimSpace(row.Body)
		}
		entry := EvolvesEntry{
			ID:             strings.TrimSpace(string(row.ID)),
			Title:          strings.TrimSpace(row.Title),
			ContentPreview: preview,
			Confidence:     row.Confidence,
			IsLatest:       row.IsLatest,
			UnitType:       row.UnitType,
		}
		if row.RelationToNext != nil {
			entry.RelationToNext = *row.RelationToNext
		}
		if row.RelationFromPrev != nil {
			entry.RelationFromPrev = *row.RelationFromPrev
		}
		if row.ClaimStatus != nil {
			entry.ClaimStatus = *row.ClaimStatus
		}
		out.Chain = append(out.Chain, entry)
	}
	if out.ChainLength == 0 {
		out.ChainLength = len(out.Chain)
	}
	return out, nil
}

// ReadGraphSnapshot builds a structured graph snapshot for one space.
//
// Each graph tool is called independently so an older Nowledge Mem server that lacks
// newer graph tools (such as find_bridge_nodes or list_communities) degrades gracefully:
// Degraded is set to true, UnsupportedTools records the missing tool names, and Warnings
// carries the exact reason instead of silently returning empty slices.
func ReadGraphSnapshot(ctx context.Context, c *Client, opts GraphSnapshotOptions) GraphSnapshot {
	spaceID := strings.TrimSpace(opts.SpaceID)
	snap := GraphSnapshot{
		SpaceID:     spaceID,
		Communities: []Community{},
		Crystals:    []Crystal{},
		Bridges:     []BridgeNode{},
	}
	if c == nil {
		snap.Degraded = true
		snap.Warnings = append(snap.Warnings, "no client: graph snapshot skipped")
		return snap
	}
	if spaceID == "" {
		spaceID = strings.TrimSpace(c.SpaceID)
		snap.SpaceID = spaceID
	}
	scoped := c.WithSpace(spaceID)

	commLimit := clampInt(opts.CommunityLimit, defaultCommunityLimit, 1, maxCommunityLimit)
	if communities, err := ListCommunities(ctx, scoped, spaceID, commLimit); err != nil {
		recordGraphDegradation(&snap, ToolListCommunities, err)
	} else {
		snap.Communities = communities
	}

	crystalLimit := clampInt(opts.CrystalLimit, defaultCrystalLimit, 1, maxCrystalLimit)
	if crystals, err := ListCrystals(ctx, scoped, spaceID, crystalLimit); err != nil {
		recordGraphDegradation(&snap, ToolListCrystals, err)
	} else {
		for _, crystal := range crystals {
			if crystal.Archived && !opts.IncludeArchivedCrystals {
				continue
			}
			snap.Crystals = append(snap.Crystals, crystal)
		}
	}

	bridgeLimit := clampInt(opts.BridgeLimit, defaultBridgeLimit, 1, maxBridgeLimit)
	if bridges, err := FindBridgeNodes(ctx, scoped, spaceID, nil, bridgeLimit); err != nil {
		recordGraphDegradation(&snap, ToolFindBridgeNodes, err)
	} else {
		snap.Bridges = bridges
	}

	if len(opts.Labels) > 0 {
		labelLimit := clampInt(opts.LabelLimit, defaultLabelLimit, 1, maxLabelLimit)
		if nodes, err := QueryByLabels(ctx, scoped, spaceID, opts.Labels, opts.LabelNodeType, labelLimit); err != nil {
			recordGraphDegradation(&snap, ToolQueryByLabels, err)
		} else {
			snap.LabeledNodes = nodes
		}
	}

	return snap
}

// SendableGraphSnapshot is the fail-closed privacy gate for graph payloads.
//
// When a run targets a remote LLM gateway and the snapshot belongs to a configured
// privacy space, SendableGraphSnapshot withholds the entire graph payload and returns
// allowed=false so community summaries, crystal bodies, and bridge names never leave
// the machine. Registered in TestProductionNeverDiscardsAPrivacyDecision.
func SendableGraphSnapshot(snapshot GraphSnapshot, privacySpaces []string, remote bool) (GraphSnapshot, bool) {
	if !remote {
		return snapshot, true
	}
	space := strings.ToLower(strings.TrimSpace(snapshot.SpaceID))
	for _, locked := range privacySpaces {
		if strings.ToLower(strings.TrimSpace(locked)) == space && space != "" {
			return GraphSnapshot{SpaceID: snapshot.SpaceID}, false
		}
	}
	return snapshot, true
}

// RedactGraphSnapshot runs every free-text field in a GraphSnapshot through the
// L1/L2 redaction engine before any remote LLM call sees it.
func RedactGraphSnapshot(engine *redact.Engine, snapshot GraphSnapshot, stats *redact.Stats) GraphSnapshot {
	if engine == nil {
		return snapshot
	}
	mask := func(text string) string {
		if text == "" {
			return ""
		}
		clean, hit := engine.Redact(text)
		if stats != nil {
			stats.Add(hit)
		}
		return clean
	}

	out := snapshot
	if len(snapshot.Communities) > 0 {
		out.Communities = make([]Community, len(snapshot.Communities))
		for i, c := range snapshot.Communities {
			c.Name = mask(c.Name)
			c.Summary = mask(c.Summary)
			if len(c.KeyMembers) > 0 {
				members := make([]string, len(c.KeyMembers))
				for j, member := range c.KeyMembers {
					members[j] = mask(member)
				}
				c.KeyMembers = members
			}
			out.Communities[i] = c
		}
	}
	if len(snapshot.Crystals) > 0 {
		out.Crystals = make([]Crystal, len(snapshot.Crystals))
		for i, cr := range snapshot.Crystals {
			cr.Title = mask(cr.Title)
			cr.Body = mask(cr.Body)
			if len(cr.Sources) > 0 {
				sources := make([]CrystalSource, len(cr.Sources))
				for j, src := range cr.Sources {
					src.Title = mask(src.Title)
					sources[j] = src
				}
				cr.Sources = sources
			}
			out.Crystals[i] = cr
		}
	}
	if len(snapshot.Bridges) > 0 {
		out.Bridges = make([]BridgeNode, len(snapshot.Bridges))
		for i, b := range snapshot.Bridges {
			b.Name = mask(b.Name)
			out.Bridges[i] = b
		}
	}
	if len(snapshot.LabeledNodes) > 0 {
		out.LabeledNodes = make([]LabeledNode, len(snapshot.LabeledNodes))
		for i, n := range snapshot.LabeledNodes {
			n.Label = mask(n.Label)
			out.LabeledNodes[i] = n
		}
	}
	return out
}

func recordGraphDegradation(snap *GraphSnapshot, tool string, err error) {
	snap.Degraded = true
	if isUnsupportedToolError(err) {
		snap.UnsupportedTools = append(snap.UnsupportedTools, tool)
	}
	snap.Warnings = append(snap.Warnings, fmt.Sprintf("%s: %v", tool, err))
}

func isUnsupportedToolError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	for _, needle := range []string{
		"unknown tool",
		"tool not found",
		"method not found",
		"not supported",
		"not implemented",
		"unrecognized tool",
	} {
		if strings.Contains(msg, needle) {
			return true
		}
	}
	return false
}

func clampInt(val, def, minVal, maxVal int) int {
	if val <= 0 {
		val = def
	}
	if val < minVal {
		return minVal
	}
	if val > maxVal {
		return maxVal
	}
	return val
}

// flexString accepts either a JSON string, a JSON number, or null and normalizes it to string.
type flexString string

func (f *flexString) UnmarshalJSON(data []byte) error {
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" || trimmed == "null" {
		*f = ""
		return nil
	}
	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(data, &s); err != nil {
			return err
		}
		*f = flexString(s)
		return nil
	}
	var num json.Number
	if err := json.Unmarshal(data, &num); err == nil {
		*f = flexString(num.String())
		return nil
	}
	var i int64
	if err := json.Unmarshal(data, &i); err == nil {
		*f = flexString(strconv.FormatInt(i, 10))
		return nil
	}
	return fmt.Errorf("expected string or number, got %s", trimmed)
}
