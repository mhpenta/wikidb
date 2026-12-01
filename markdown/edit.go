package markdown

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// TextNotFoundError is a replace whose old text is not in the body.
type TextNotFoundError struct {
	// WhitespaceDiffers means the text is there if spaces and line breaks are
	// ignored, so the caller probably has the words right and the layout wrong.
	WhitespaceDiffers bool
}

func (e *TextNotFoundError) Error() string { return "the text to replace is not in the body" }

// AmbiguousTextError is a replace whose old text is in the body more than once.
type AmbiguousTextError struct {
	Count int
	// Matches are the first few places it appears.
	Matches []Match
}

func (e *AmbiguousTextError) Error() string {
	return fmt.Sprintf("the text to replace appears %d times", e.Count)
}

// Match is one place a piece of text appears.
type Match struct {
	// Line is the line the text starts on, counting from 1.
	Line int
	// Context is that line, shortened if it is long.
	Context string
}

const (
	maxMatches = 5
	maxContext = 120
)

// ReplaceText swaps one exact piece of the body. The old text must appear exactly
// once, so the caller cannot change a place it did not mean.
func ReplaceText(body, old, replacement string) (string, error) {
	if old == "" {
		return "", &TextNotFoundError{}
	}
	first := strings.Index(body, old)
	if first < 0 {
		loose := strings.Join(strings.Fields(old), " ")
		return "", &TextNotFoundError{
			WhitespaceDiffers: loose != "" && strings.Contains(strings.Join(strings.Fields(body), " "), loose),
		}
	}
	if strings.Contains(body[first+1:], old) {
		ambiguous := &AmbiguousTextError{}
		// Matches may overlap, so the search moves on by one byte, not by a match.
		for at := first; at >= 0; {
			ambiguous.Count++
			if len(ambiguous.Matches) < maxMatches {
				ambiguous.Matches = append(ambiguous.Matches, matchAt(body, at))
			}
			next := strings.Index(body[at+1:], old)
			if next < 0 {
				break
			}
			at += 1 + next
		}
		return "", ambiguous
	}
	return body[:first] + replacement + body[first+len(old):], nil
}

func matchAt(body string, at int) Match {
	start := strings.LastIndexByte(body[:at], '\n') + 1
	end := len(body)
	if i := strings.IndexByte(body[at:], '\n'); i >= 0 {
		end = at + i
	}
	context := strings.TrimSpace(body[start:end])
	if utf8.RuneCountInString(context) > maxContext {
		context = string([]rune(context)[:maxContext]) + "..."
	}
	return Match{Line: 1 + strings.Count(body[:at], "\n"), Context: context}
}

// ReplaceSection replaces everything under a heading, up to the next heading of
// the same or a higher level. The heading line stays, and so does everything
// outside the section. Empty content leaves the heading with nothing under it.
//
// If the content begins with the section's own heading line, that line is
// dropped, since callers often send the heading along with the text.
func ReplaceSection(body, heading, content string) (string, error) {
	d := Parse(body)
	i, err := d.find(heading)
	if err != nil {
		return "", err
	}
	s := d.sections[i]
	content = strings.Trim(withoutHeading(content, s.Heading), "\r\n")

	var b strings.Builder
	b.WriteString(strings.TrimRight(body[:s.body], "\r\n"))
	b.WriteString("\n")
	if strings.TrimSpace(content) != "" {
		b.WriteString("\n")
		b.WriteString(content)
		b.WriteString("\n")
	}
	if s.end < len(body) {
		b.WriteString("\n")
		b.WriteString(body[s.end:])
	}
	return b.String(), nil
}

// withoutHeading drops a first line that repeats a heading.
func withoutHeading(content string, heading Heading) string {
	trimmed := strings.TrimLeft(content, "\r\n")
	first, rest, _ := strings.Cut(trimmed, "\n")
	level, text, ok := parseHeading(strings.TrimSuffix(first, "\r"))
	if !ok || level != heading.Level {
		return content
	}
	if normalize(text) != normalize(heading.Text) {
		return content
	}
	return rest
}

// Append adds text at the end of the body, or at the end of one section's own
// text when a heading is given. A section's own text stops at its first
// subsection, so text appended to "Assets" lands before "### Notes" under it.
//
// The new text follows a blank line, with one exception: a list item added after
// a list item, or a table row after a table row, follows directly, so the list or
// table grows instead of a second one starting.
func Append(body, heading, text string) (string, error) {
	text = strings.Trim(text, "\r\n")
	if strings.TrimSpace(text) == "" {
		return body, nil
	}
	at, floor := len(body), 0
	if heading != "" {
		d := Parse(body)
		i, err := d.find(heading)
		if err != nil {
			return "", err
		}
		// floor is where the section's own text starts. Above it is the heading.
		at, floor = d.sections[i].own, d.sections[i].body
	}
	before, after := strings.TrimRight(body[:at], " \t\r\n"), body[at:]

	var b strings.Builder
	b.WriteString(before)
	if before != "" {
		b.WriteString("\n")
		if len(before) <= floor || !continues(lastLine(before), firstLine(text)) {
			b.WriteString("\n")
		}
	}
	b.WriteString(text)
	b.WriteString("\n")
	if after != "" {
		b.WriteString("\n")
		b.WriteString(after)
	}
	return b.String(), nil
}

func lastLine(s string) string { return s[strings.LastIndexByte(s, '\n')+1:] }

func firstLine(s string) string {
	line, _, _ := strings.Cut(s, "\n")
	return line
}

// continues reports whether next carries on the list or table that previous is
// part of.
func continues(previous, next string) bool {
	return (isListItem(previous) && isListItem(next)) || (isTableRow(previous) && isTableRow(next))
}

func isTableRow(line string) bool { return strings.HasPrefix(strings.TrimSpace(line), "|") }

// isListItem recognizes "- x", "* x", "+ x", "1. x" and "1) x".
func isListItem(line string) bool {
	line = strings.TrimLeft(line, " \t")
	if len(line) >= 2 && strings.ContainsRune("-*+", rune(line[0])) && line[1] == ' ' {
		return true
	}
	digits := strings.IndexFunc(line, func(r rune) bool { return !unicode.IsDigit(r) })
	return digits > 0 && digits+1 < len(line) && (line[digits] == '.' || line[digits] == ')') && line[digits+1] == ' '
}
