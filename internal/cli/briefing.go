package cli

import (
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/johnwangggg/memory-collider/internal/collide"
	"github.com/johnwangggg/memory-collider/internal/config"
	"github.com/johnwangggg/memory-collider/internal/mem"
	"github.com/johnwangggg/memory-collider/internal/trace"
)

// loadBriefing reads steps 1–3 of the Mem pipeline (设计规格 FR-2): the space profile
// and its instructions, the current Working Memory, the skills Mem already compiled,
// and its crystals. It is the same read as loadConstraints, done once, so a run makes
// one pass over the user's context rather than two.
//
// Every failure is a warning and costs only what that call was reading: a Mem outage
// must not cost the user the findings the local adapters already produced, and a Space
// with nothing in it is a normal answer, not an error.
func loadBriefing(cmd *cobra.Command, cfg *config.Config, space, query string, days int) collide.Briefing {
	out, _ := readMemPipeline(cmd, cfg, space, query, days)
	return out
}

// readMemPipeline returns both halves of the read: the briefing that travels with the
// prompt, and the human rulings that become a veto. They are read together because
// both come from the same Space and a second pass would cost a second round trip for
// information the first pass already had.
func readMemPipeline(cmd *cobra.Command, cfg *config.Config, space, query string, days int) (collide.Briefing, []collide.Constraint) {
	source := cfg.LocalSources.NowledgeMem
	if !source.Enabled {
		return collide.Briefing{}, nil
	}
	if strings.TrimSpace(source.MCPURL) == "" {
		// The wired-but-unreachable case is exactly what the fallback file is
		// for: a machine that keeps its working memory in a file has no MCP
		// server, and a briefing read from disk still beats no context at all.
		fmt.Fprintln(cmd.ErrOrStderr(), "  warn: local_sources.nowledge_mem.mcp_url is empty; reading the fallback file only")
		briefing := collide.Briefing{}
		if text := readFallbackWorkingMemory(cmd, source.FallbackWorkingMemoryPath); text != "" {
			briefing.WorkingMemory = text
			fmt.Fprintf(cmd.ErrOrStderr(), "  mem: working memory read from %s (%d chars)\n", config.ExpandPath(source.FallbackWorkingMemoryPath), len([]rune(text)))
		}
		return briefing, nil
	}
	client := mem.New(source.MCPURL, source.AppName, space, 20)
	pipeline := mem.ReadPipeline(cmd.Context(), client, space, query, days)
	for _, warning := range pipeline.Warnings {
		fmt.Fprintf(cmd.ErrOrStderr(), "  warn: nowledge mem: %s\n", warning)
	}

	briefing := collide.Briefing{SpaceID: space}
	if pipeline.Space.ID != "" {
		briefing.SpaceID = pipeline.Space.ID
		briefing.Instructions = strings.TrimSpace(pipeline.Space.Instructions)
		briefing.Memories = pipeline.Space.Memories
	}
	if pipeline.Briefing.Exists {
		briefing.WorkingMemory = trimBriefing(pipeline.Briefing.Content, briefingMemoryChars)
	} else if text := readFallbackWorkingMemory(cmd, source.FallbackWorkingMemoryPath); text != "" {
		// The server answered but had no briefing for today. Reading the file
		// keeps a machine mid-migration useful instead of silently context-free.
		briefing.WorkingMemory = text
		fmt.Fprintf(cmd.ErrOrStderr(), "  mem: no working memory in the Space; read %s instead\n", config.ExpandPath(source.FallbackWorkingMemoryPath))
	}
	for _, match := range pipeline.Skills {
		briefing.Skills = append(briefing.Skills, collide.BriefingSkill{
			ID:          match.ID,
			Name:        firstNonEmpty(match.Name, match.Title),
			Description: match.Description,
		})
	}
	for _, crystal := range pipeline.Crystals {
		title := firstNonEmpty(crystal.Title, crystal.ID)
		briefing.Crystals = append(briefing.Crystals, title)
		sourceIDs := make([]string, 0, len(crystal.Sources))
		for _, src := range crystal.Sources {
			if strings.TrimSpace(src.ID) != "" {
				sourceIDs = append(sourceIDs, src.ID)
			}
		}
		briefing.CrystalDetails = append(briefing.CrystalDetails, collide.BriefingCrystal{
			ID:         crystal.ID,
			Title:      title,
			Body:       trimBriefing(crystal.Body, 600),
			UnitType:   crystal.UnitType,
			Importance: crystal.Importance,
			SourceIDs:  sourceIDs,
		})
	}
	for _, community := range pipeline.Communities {
		briefing.Communities = append(briefing.Communities, collide.BriefingCommunity{
			ID:          community.ID,
			Name:        community.Name,
			Summary:     trimBriefing(community.Summary, 400),
			MemberCount: community.MemberCount,
		})
	}

	rulings := make([]collide.Constraint, 0, len(pipeline.Rulings))
	for _, ruling := range pipeline.Rulings {
		rulings = append(rulings, collide.Constraint{
			SpaceID:       ruling.SpaceID,
			MemoryID:      ruling.MemoryID,
			Title:         ruling.Title,
			Content:       ruling.Content,
			SourcePointer: ruling.SourcePointer,
		})
	}

	if !briefing.Empty() {
		fmt.Fprintf(cmd.ErrOrStderr(), "  mem: %d memory(ies), %d compiled skill(s), %d crystal(s), instructions %s\n",
			briefing.Memories, len(briefing.Skills), len(briefing.Crystals), presentWord(briefing.Instructions != ""))
	}
	if len(rulings) > 0 {
		fmt.Fprintf(cmd.ErrOrStderr(), "  %d human ruling(s) in force; a patch that erases one is refused\n", len(rulings))
	}
	return briefing, rulings
}

// readFallbackWorkingMemory reads the configured stand-in for a Mem briefing.
// A path that is simply absent is not a warning: the shipped default points at
// ~/ai-now/memory.md, which most machines do not have. A path that exists and
// cannot be read is a warning, because the user configured it and silence would
// look like an empty briefing.
func readFallbackWorkingMemory(cmd *cobra.Command, path string) string {
	path = strings.TrimSpace(path)
	if path == "" {
		return ""
	}
	expanded := config.ExpandPath(path)
	raw, err := os.ReadFile(expanded)
	if err != nil {
		if !os.IsNotExist(err) {
			fmt.Fprintf(cmd.ErrOrStderr(), "  warn: fallback working memory %s: %v\n", expanded, err)
		}
		return ""
	}
	return trimBriefing(string(raw), briefingMemoryChars)
}

const (
	// briefingMemoryChars bounds the Working Memory excerpt. The briefing is context,
	// not evidence: a 6 KB briefing would buy tokens no cluster is allowed to cite.
	briefingMemoryChars   = 1500
	briefingQueryChars    = 400
	briefingFallbackQuery = "工程实践 调试 修复 验证 规则"
)

// trimBriefing cuts the briefing at a line boundary so the model reads whole bullets
// rather than half a sentence.
func trimBriefing(text string, limit int) string {
	text = strings.TrimSpace(text)
	if len([]rune(text)) <= limit {
		return text
	}
	runes := []rune(text)[:limit]
	if cut := strings.LastIndex(string(runes), "\n"); cut > limit/2 {
		return strings.TrimSpace(string(runes)[:cut])
	}
	return strings.TrimSpace(string(runes)) + "…"
}

func presentWord(present bool) string {
	if present {
		return "present"
	}
	return "absent"
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

// briefingQuery seeds find_skills from the run's own friction text.
//
// Recall is the point: asking Mem "which of your skills match what I am about to
// audit" only means something when the question names the work. The most recent user
// message of the longest selected thread is the closest thing to "what this session
// was about", and it is already local, so no extra read is needed.
func briefingQuery(threads []trace.Thread) string {
	best := ""
	bestLength := 0
	for _, thread := range threads {
		if len(thread.Messages) < bestLength {
			continue
		}
		for index := len(thread.Messages) - 1; index >= 0; index-- {
			message := thread.Messages[index]
			if message.Role != trace.RoleUser || strings.TrimSpace(message.Content) == "" {
				continue
			}
			best, bestLength = message.Content, len(thread.Messages)
			break
		}
	}
	if trimmed := trimBriefing(best, briefingQueryChars); trimmed != "" {
		return trimmed
	}
	// A run with no user message has nothing to say about itself; the generic query
	// still returns the user's most relevant compiled skills, which is better than
	// skipping the read and pretending Mem has none.
	return briefingFallbackQuery
}
