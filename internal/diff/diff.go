// Package diff produces unified diffs of text for the interface review of
// what the agent changed. It has no external dependencies: the common
// prefix and suffix of the two texts are trimmed away, and the remainder is
// compared with a longest-common-subsequence table under a size cap; a pair
// too large for the table falls back to a plain delete-then-insert block.
package diff

import (
	"fmt"
	"strings"
)

// DefaultContext is how many unchanged lines surround a change in the output.
const DefaultContext = 3

// maxDPCells caps the LCS table: a comparison above it falls back to the
// plain block, keeping the diff responsive on huge files.
const maxDPCells = 2_000_000

// Unified returns the unified diff of oldText and newText with the given
// number of context lines. Identical texts produce an empty string.
func Unified(oldText, newText string, context int) string {
	if context < 0 {
		context = 0
	}
	if oldText == newText {
		return ""
	}
	oldLines := splitLines(oldText)
	newLines := splitLines(newText)
	// Trim the common head and tail: only the middle goes to the LCS table.
	head := 0
	for head < len(oldLines) && head < len(newLines) && oldLines[head] == newLines[head] {
		head++
	}
	tail := 0
	for tail < len(oldLines)-head && tail < len(newLines)-head &&
		oldLines[len(oldLines)-1-tail] == newLines[len(newLines)-1-tail] {
		tail++
	}
	oldMid := oldLines[head : len(oldLines)-tail]
	newMid := newLines[head : len(newLines)-tail]
	var mid []edit
	if len(oldMid)*len(newMid) > maxDPCells {
		for _, line := range oldMid {
			mid = append(mid, edit{opDel, line})
		}
		for _, line := range newMid {
			mid = append(mid, edit{opIns, line})
		}
	} else {
		mid = lcsOps(oldMid, newMid)
	}
	steps := numberSteps(oldLines, newLines, head, tail, mid)
	return render(steps, context)
}

// op is the kind of one step of the edit script.
type op int

const (
	opSame op = iota
	opDel
	opIns
)

// edit is one step of the edit script over the middle of the two texts.
type edit struct {
	kind op
	line string
}

// step is one numbered line of the full diff: head, middle, and tail alike.
type step struct {
	kind  op
	line  string
	oldNo int // position in the old file; for an insertion, the line it follows
	newNo int // position in the new file; for a deletion, the line it precedes
}

// numberSteps builds the full step list: the unchanged head and tail around
// the middle edit script, each step carrying its line numbers.
func numberSteps(oldLines, newLines []string, head, tail int, mid []edit) []step {
	var steps []step
	oldNo, newNo := 1, 1
	same := func(line string) {
		steps = append(steps, step{opSame, line, oldNo, newNo})
		oldNo++
		newNo++
	}
	for i := 0; i < head; i++ {
		same(oldLines[i])
	}
	for _, e := range mid {
		switch e.kind {
		case opSame:
			same(e.line)
		case opDel:
			steps = append(steps, step{opDel, e.line, oldNo, newNo})
			oldNo++
		case opIns:
			steps = append(steps, step{opIns, e.line, oldNo, newNo})
			newNo++
		}
	}
	for i := len(oldLines) - tail; i < len(oldLines); i++ {
		same(oldLines[i])
	}
	return steps
}

// lcsOps computes the edit script of the two slices with a classic LCS table.
func lcsOps(oldLines, newLines []string) []edit {
	a, b := len(oldLines), len(newLines)
	table := make([][]int32, a+1)
	for i := range table {
		table[i] = make([]int32, b+1)
	}
	for i := a - 1; i >= 0; i-- {
		for j := b - 1; j >= 0; j-- {
			switch {
			case oldLines[i] == newLines[j]:
				table[i][j] = table[i+1][j+1] + 1
			case table[i+1][j] >= table[i][j+1]:
				table[i][j] = table[i+1][j]
			default:
				table[i][j] = table[i][j+1]
			}
		}
	}
	var ops []edit
	i, j := 0, 0
	for i < a && j < b {
		switch {
		case oldLines[i] == newLines[j]:
			ops = append(ops, edit{opSame, oldLines[i]})
			i++
			j++
		case table[i+1][j] >= table[i][j+1]:
			ops = append(ops, edit{opDel, oldLines[i]})
			i++
		default:
			ops = append(ops, edit{opIns, newLines[j]})
			j++
		}
	}
	for ; i < a; i++ {
		ops = append(ops, edit{opDel, oldLines[i]})
	}
	for ; j < b; j++ {
		ops = append(ops, edit{opIns, newLines[j]})
	}
	return ops
}

// splitLines splits a text into lines, dropping the trailing empty line a
// final newline produces.
func splitLines(text string) []string {
	lines := strings.Split(text, "\n")
	if n := len(lines); n > 0 && lines[n-1] == "" {
		lines = lines[:n-1]
	}
	return lines
}

// render groups the changed steps into hunks with the context lines around
// them and formats the unified diff text.
func render(steps []step, context int) string {
	var changes []int
	for i, s := range steps {
		if s.kind != opSame {
			changes = append(changes, i)
		}
	}
	if len(changes) == 0 {
		return ""
	}
	// Cluster the changes whose context windows touch or overlap.
	type cluster struct{ first, last int }
	var clusters []cluster
	for _, idx := range changes {
		if n := len(clusters); n > 0 && idx-clusters[n-1].last <= 2*context+1 {
			clusters[n-1].last = idx
			continue
		}
		clusters = append(clusters, cluster{idx, idx})
	}
	var b strings.Builder
	for _, c := range clusters {
		start := c.first - context
		if start < 0 {
			start = 0
		}
		end := c.last + context
		if end > len(steps)-1 {
			end = len(steps) - 1
		}
		oldCount, newCount := 0, 0
		for i := start; i <= end; i++ {
			switch steps[i].kind {
			case opSame:
				oldCount++
				newCount++
			case opDel:
				oldCount++
			case opIns:
				newCount++
			}
		}
		firstOld, firstNew := steps[start].oldNo, steps[start].newNo
		if oldCount == 0 {
			firstOld = 0
		}
		if newCount == 0 {
			firstNew = 0
		}
		fmt.Fprintf(&b, "@@ -%d,%d +%d,%d @@\n", firstOld, oldCount, firstNew, newCount)
		for i := start; i <= end; i++ {
			s := steps[i]
			switch s.kind {
			case opSame:
				fmt.Fprintf(&b, " %s\n", s.line)
			case opDel:
				fmt.Fprintf(&b, "-%s\n", s.line)
			case opIns:
				fmt.Fprintf(&b, "+%s\n", s.line)
			}
		}
	}
	return b.String()
}
