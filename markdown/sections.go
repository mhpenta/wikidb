package markdown

import (
	"fmt"
	"strings"
)

// SectionNotFoundError is a heading that names no section.
type SectionNotFoundError struct {
	Heading string
	// Available lists the headings the body does have, in order.
	Available []string
}

func (e *SectionNotFoundError) Error() string {
	return fmt.Sprintf("no heading reads %q", e.Heading)
}

// AmbiguousSectionError is a heading that names more than one section.
type AmbiguousSectionError struct {
	Heading string
	// Matches are the headings it could mean.
	Matches []Heading
}

func (e *AmbiguousSectionError) Error() string {
	return fmt.Sprintf("%d headings read %q", len(e.Matches), e.Heading)
}

// Outline returns the body's headings in order.
func (d *Document) Outline() []Heading {
	outline := make([]Heading, len(d.sections))
	for i, s := range d.sections {
		outline[i] = s.Heading
	}
	return outline
}

// Lead returns the text before the first heading.
func (d *Document) Lead() string {
	if len(d.sections) == 0 {
		return d.source
	}
	return d.source[:d.sections[0].start]
}

// Section returns a section's text: its heading line and everything up to the
// next heading of the same or a higher level, so it includes its subsections.
//
// The heading is matched by its text, ignoring case and extra space. Writing it
// with its # marks, as in "### Notes", also requires that level, which tells
// apart two headings with the same text at different levels.
func (d *Document) Section(heading string) (string, error) {
	i, err := d.find(heading)
	if err != nil {
		return "", err
	}
	return d.source[d.sections[i].start:d.sections[i].end], nil
}

// find returns the index of the one section a heading names.
func (d *Document) find(heading string) (int, error) {
	level, key := headingKey(heading)
	found := -1
	var matches []Heading
	for i, s := range d.sections {
		if normalize(s.Text) != key || (level != 0 && level != s.Level) {
			continue
		}
		found = i
		matches = append(matches, s.Heading)
	}
	switch len(matches) {
	case 1:
		return found, nil
	case 0:
		missing := &SectionNotFoundError{Heading: heading}
		for _, s := range d.sections {
			missing.Available = append(missing.Available, s.Text)
		}
		return 0, missing
	default:
		return 0, &AmbiguousSectionError{Heading: heading, Matches: matches}
	}
}

// headingKey reads a heading as a caller names it. level is zero unless it was
// written with # marks.
func headingKey(heading string) (level int, key string) {
	heading = strings.TrimSpace(heading)
	if n, title, ok := parseHeading(heading); ok {
		level, heading = n, title
	}
	return level, normalize(heading)
}

// normalize reduces a heading's text to the form headings are compared in.
func normalize(text string) string {
	return strings.ToLower(strings.Join(strings.Fields(text), " "))
}
