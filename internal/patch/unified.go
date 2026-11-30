package patch

import (
	"fmt"
	"strings"
)

// opKind is one line's role in a unified diff.
type opKind int

const (
	opEqual opKind = iota
	opDelete
	opInsert
)

// diffLine is one line of the edit script.
type diffLine struct {
	kind opKind
	text string
}

// UnifiedDiff renders a patch a maintainer can apply with `git apply`.
//
// The display diff `Diff` returns is written for a terminal reader: it collapses
// everything into one hunk and uses our own header. A contribution has to be the
// real thing instead, because a maintainer will paste it into a repository, and a
// patch that only looks like a patch wastes their first attempt.
func UnifiedDiff(name, before, after string) string {
	if before == after {
		return ""
	}
	oldLines := splitLines(before)
	newLines := splitLines(after)
	script := editScript(oldLines, newLines)
	if len(script) == 0 {
		return ""
	}

	var b strings.Builder
	// A file that did not exist has no old side to name. `git apply` reads
	// `--- a/SKILL.md` with a `-0,0` hunk as an edit to a file it cannot find and
	// rejects the whole patch; `/dev/null` is how it is told the file is new.
	if before == "" {
		fmt.Fprintf(&b, "--- /dev/null\n")
	} else {
		fmt.Fprintf(&b, "--- a/%s\n", name)
	}
	fmt.Fprintf(&b, "+++ b/%s\n", name)

	for _, h := range hunks(script, 3) {
		writeHunk(&b, h)
	}
	return b.String()
}

// missingNewline marks a final line that the file does not terminate with a
// newline. It takes part in comparison on purpose: "- first." and "- first." plus
// this marker are different lines, and a diff that treats them as equal cannot be
// applied, because git has nothing to key the "\ No newline at end of file"
// marker to.
const missingNewline = "\x00"

// splitLines splits text into lines the way git counts them: a trailing newline
// terminates the last line, it does not start an empty one. Counting the trailing
// empty element is what makes a hunk claim one line more than the file has, and
// `git apply` then rejects a patch that is otherwise perfect.
func splitLines(text string) []string {
	if text == "" {
		return nil
	}
	if strings.HasSuffix(text, "\n") {
		return strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	}
	lines := strings.Split(text, "\n")
	lines[len(lines)-1] += missingNewline
	return lines
}

// editScript is a plain LCS diff. It is quadratic, which is fine: a skill body is
// a few hundred lines and the alternative costs a dependency for no benefit.
func editScript(oldLines, newLines []string) []diffLine {
	n, m := len(oldLines), len(newLines)
	table := make([][]int, n+1)
	for i := range table {
		table[i] = make([]int, m+1)
	}
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if oldLines[i] == newLines[j] {
				table[i][j] = table[i+1][j+1] + 1
				continue
			}
			if table[i+1][j] >= table[i][j+1] {
				table[i][j] = table[i+1][j]
			} else {
				table[i][j] = table[i][j+1]
			}
		}
	}

	script := make([]diffLine, 0, n+m)
	i, j := 0, 0
	for i < n && j < m {
		switch {
		case oldLines[i] == newLines[j]:
			script = append(script, diffLine{opEqual, oldLines[i]})
			i++
			j++
		case table[i+1][j] >= table[i][j+1]:
			script = append(script, diffLine{opDelete, oldLines[i]})
			i++
		default:
			script = append(script, diffLine{opInsert, newLines[j]})
			j++
		}
	}
	for ; i < n; i++ {
		script = append(script, diffLine{opDelete, oldLines[i]})
	}
	for ; j < m; j++ {
		script = append(script, diffLine{opInsert, newLines[j]})
	}
	return script
}

// hunk is a contiguous region plus its context.
type hunk struct {
	oldStart, oldCount int
	newStart, newCount int
	// from is the index of the first script line this hunk covers.
	from  int
	lines []diffLine
}

// hunks groups the script into regions with at most `context` equal lines
// between them. Two changes separated by more context than that are separate
// hunks, exactly as git writes them.
func hunks(script []diffLine, context int) []hunk {
	var changes []int
	for index, line := range script {
		if line.kind != opEqual {
			changes = append(changes, index)
		}
	}
	if len(changes) == 0 {
		return nil
	}

	// Walk the script tracking the 1-based line numbers a hunk header needs.
	oldLine, newLine := 1, 1
	numbers := make([]struct{ old, new int }, len(script))
	for index, line := range script {
		numbers[index] = struct{ old, new int }{oldLine, newLine}
		switch line.kind {
		case opEqual:
			oldLine++
			newLine++
		case opDelete:
			oldLine++
		case opInsert:
			newLine++
		}
	}

	var out []hunk
	for start := 0; start < len(changes); {
		first := changes[start]
		last := first
		next := start + 1
		for next < len(changes) && changes[next]-last <= 2*context {
			last = changes[next]
			next++
		}
		from := max(0, first-context)
		to := min(len(script), last+context+1)
		start = next

		h := hunk{oldStart: numbers[from].old, newStart: numbers[from].new, from: from}
		for _, line := range script[from:to] {
			h.lines = append(h.lines, line)
			switch line.kind {
			case opEqual:
				h.oldCount++
				h.newCount++
			case opDelete:
				h.oldCount++
			case opInsert:
				h.newCount++
			}
		}
		out = append(out, h)
	}
	return out
}

func writeHunk(b *strings.Builder, h hunk) {
	oldStart := h.oldStart
	if h.oldCount == 0 {
		// git writes the line *before* an empty range.
		oldStart = max(0, h.oldStart-1)
	}
	newStart := h.newStart
	if h.newCount == 0 {
		newStart = max(0, h.newStart-1)
	}
	fmt.Fprintf(b, "@@ -%d,%d +%d,%d @@\n", oldStart, h.oldCount, newStart, h.newCount)
	for _, line := range h.lines {
		text, unterminated := strings.CutSuffix(line.text, missingNewline)
		switch line.kind {
		case opEqual:
			b.WriteString(" " + text + "\n")
		case opDelete:
			b.WriteString("-" + text + "\n")
		case opInsert:
			b.WriteString("+" + text + "\n")
		}
		// git reads this marker only when it immediately follows its line.
		if unterminated {
			b.WriteString(noNewlineMarker)
		}
	}
}

// noNewlineMarker is git's own wording, and it must be the literal text or git
// reads the marker as a context line.
const noNewlineMarker = "\\ No newline at end of file\n"
