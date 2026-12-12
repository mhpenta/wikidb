package wiki

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

const (
	// maxDiffCells limits the table that comparing two texts needs. Past it, the
	// part that differs is shown as wholly removed and wholly added.
	maxDiffCells = 4 << 20
	// maxDiffLineBytes bounds the text shown from any one line.
	maxDiffLineBytes = 240
	// diffLineContextBytes is the context before a change late in a long line.
	diffLineContextBytes = 32
)

// diffLines compares two texts line by line and returns what changed in the
// unified form agents already know from patches:
//
//	@@ -3,4 +3,5 @@
//	 a line both have
//	-a line only the first has
//	+a line only the second has
//
// Each change is shown with up to context unchanged lines around it. The result
// has at most maxLines lines, not counting the @@ headers, and truncated reports
// whether lines or parts of lines were left out. Two equal texts give an empty
// diff.
func diffLines(before, after string, context, maxLines int) (diff string, truncated bool) {
	ops := diffOps(splitLines(before), splitLines(after))
	markEOF := before != "" && after != "" && strings.HasSuffix(before, "\n") != strings.HasSuffix(after, "\n")
	show := make([]bool, len(ops))
	for i, op := range ops {
		if op.kind == ' ' {
			continue
		}
		for k := max(0, i-context); k <= min(len(ops)-1, i+context); k++ {
			show[k] = true
		}
	}

	var b strings.Builder
	written := 0
	oldLine, newLine := 1, 1
	for i := 0; i < len(ops); {
		if !show[i] {
			oldLine, newLine = oldLine+1, newLine+1
			i++
			continue
		}
		end := i
		oldCount, newCount := 0, 0
		for end < len(ops) && show[end] {
			if ops[end].kind != '+' {
				oldCount++
			}
			if ops[end].kind != '-' {
				newCount++
			}
			end++
		}
		if written >= maxLines {
			return b.String(), true
		}
		focusReplacements(ops[i:end])
		fmt.Fprintf(&b, "@@ -%d,%d +%d,%d @@\n", oldLine, oldCount, newLine, newCount)
		for _, op := range ops[i:end] {
			if written >= maxLines {
				return b.String(), true
			}
			b.WriteByte(op.kind)
			line, terminated := strings.CutSuffix(op.line, "\n")
			truncated = truncated || len(line) > maxDiffLineBytes
			b.WriteString(lineExcerpt(line, op.start))
			b.WriteByte('\n')
			written++
			if markEOF && !terminated {
				if written >= maxLines {
					return b.String(), true
				}
				b.WriteString("\\ No newline at end of file\n")
				written++
			}
		}
		oldLine, newLine = oldLine+oldCount, newLine+newCount
		i = end
	}
	return b.String(), truncated
}

// diffOp is one line of a comparison: ' ' for a line both texts have, '-' for a
// line only the first has, and '+' for a line only the second has.
type diffOp struct {
	kind  byte
	line  string
	start int
}

func splitLines(text string) []string {
	if text == "" {
		return nil
	}
	// Compare the terminator too, without inventing a trailing empty line.
	lines := strings.SplitAfter(text, "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

// focusReplacements pairs removed and added lines in each run of edits. When
// a pair shares a long prefix, start the excerpt close to where they differ.
func focusReplacements(ops []diffOp) {
	var removed, added []int
	for len(ops) > 0 {
		if ops[0].kind == ' ' {
			ops = ops[1:]
			continue
		}
		removed, added = removed[:0], added[:0]
		end := 0
		for end < len(ops) && ops[end].kind != ' ' {
			if ops[end].kind == '-' {
				removed = append(removed, end)
			} else {
				added = append(added, end)
			}
			end++
		}
		for i := range min(len(removed), len(added)) {
			before, after := &ops[removed[i]], &ops[added[i]]
			if max(len(before.line), len(after.line)) <= maxDiffLineBytes {
				continue
			}
			prefix, limit := 0, min(len(before.line), len(after.line))
			for prefix < limit && before.line[prefix] == after.line[prefix] {
				prefix++
			}
			if prefix >= maxDiffLineBytes-diffLineContextBytes {
				before.start, after.start = prefix-diffLineContextBytes, prefix-diffLineContextBytes
			}
		}
		ops = ops[end:]
	}
}

func lineExcerpt(line string, start int) string {
	if len(line) <= maxDiffLineBytes {
		return line
	}
	for start > 0 && !utf8.RuneStart(line[start]) {
		start--
	}
	end := min(start+maxDiffLineBytes, len(line))
	for end < len(line) && !utf8.RuneStart(line[end]) {
		end--
	}
	excerpt := line[start:end]
	if start > 0 {
		excerpt = "..." + excerpt
	}
	if end < len(line) {
		excerpt += "..."
	}
	return excerpt
}

// diffOps lines two texts up by their longest common subsequence of lines. Most
// edits change a small part of a page, so the lines both texts start and end
// with are set aside first, and only the part between is compared.
func diffOps(a, b []string) []diffOp {
	prefix := 0
	for prefix < len(a) && prefix < len(b) && a[prefix] == b[prefix] {
		prefix++
	}
	suffix := 0
	for suffix < len(a)-prefix && suffix < len(b)-prefix && a[len(a)-1-suffix] == b[len(b)-1-suffix] {
		suffix++
	}
	ops := make([]diffOp, 0, len(a)+len(b))
	for _, line := range a[:prefix] {
		ops = append(ops, diffOp{kind: ' ', line: line})
	}
	ops = diffMiddle(ops, a[prefix:len(a)-suffix], b[prefix:len(b)-suffix])
	for _, line := range a[len(a)-suffix:] {
		ops = append(ops, diffOp{kind: ' ', line: line})
	}
	return ops
}

func diffMiddle(ops []diffOp, a, b []string) []diffOp {
	n, m := len(a), len(b)
	i, j := 0, 0
	if n > 0 && m > 0 && n*m <= maxDiffCells {
		// common[i*width+j] is how many lines a[i:] and b[j:] share, in order.
		width := m + 1
		common := make([]int32, (n+1)*width)
		for i := n - 1; i >= 0; i-- {
			for j := m - 1; j >= 0; j-- {
				if a[i] == b[j] {
					common[i*width+j] = common[(i+1)*width+j+1] + 1
				} else {
					common[i*width+j] = max(common[(i+1)*width+j], common[i*width+j+1])
				}
			}
		}
		for i < n && j < m {
			switch {
			case a[i] == b[j]:
				ops = append(ops, diffOp{kind: ' ', line: a[i]})
				i, j = i+1, j+1
			case common[(i+1)*width+j] >= common[i*width+j+1]:
				ops = append(ops, diffOp{kind: '-', line: a[i]})
				i++
			default:
				ops = append(ops, diffOp{kind: '+', line: b[j]})
				j++
			}
		}
	}
	for ; i < n; i++ {
		ops = append(ops, diffOp{kind: '-', line: a[i]})
	}
	for ; j < m; j++ {
		ops = append(ops, diffOp{kind: '+', line: b[j]})
	}
	return ops
}
