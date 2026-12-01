package wiki

import (
	"fmt"
	"strings"
	"unicode"
)

// NormalizeName reduces a title or an alias to the form names are compared in:
// lower case, with every run of spaces and punctuation turned into one space.
// "ACME Corp." and "acme corp" are then the same name.
func NormalizeName(name string) string {
	var b strings.Builder
	gap := false
	for _, r := range strings.ToLower(name) {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			gap = true
			continue
		}
		if gap && b.Len() > 0 {
			b.WriteByte(' ')
		}
		gap = false
		b.WriteRune(r)
	}
	return b.String()
}

// holder is a page that already has a name.
type holder struct {
	Slug  string `json:"slug"`
	Title string `json:"title"`
	Kind  string `json:"kind"`
	// Name is the name that matched, as the caller wrote it.
	Name     string `json:"name"`
	Archived bool   `json:"archived,omitempty"`
}

func contentNames(content Content) []string {
	return append([]string{content.Title}, content.Aliases...)
}

// CheckNewPageNames reports a possible duplicate if any title or alias is taken.
// lookup receives a normalized name and returns every page that currently holds it.
func CheckNewPageNames(content Content, lookup func(string) ([]PageSummary, error)) error {
	matches, err := matchNames(contentNames(content), lookup)
	if err != nil || len(matches) == 0 {
		return err
	}
	first := matches[0]
	return &Error{
		Code:    CodePossibleDuplicate,
		Message: fmt.Sprintf("page %q already has the name %q. Edit that page instead, or set allow_duplicate_name if this is a different subject with the same name", first.Slug, first.Name),
		Details: map[string]any{"matches": matches},
	}
}

// matchNames lists each page once and retains the first name that matched it.
func matchNames(names []string, lookup func(string) ([]PageSummary, error)) ([]holder, error) {
	var matches []holder
	seen := map[string]bool{}
	for _, name := range names {
		normalized := NormalizeName(name)
		if normalized == "" {
			continue
		}
		pages, err := lookup(normalized)
		if err != nil {
			return nil, err
		}
		for _, page := range pages {
			if !seen[page.Slug] {
				matches = append(matches, holder{Slug: page.Slug, Title: page.Title, Kind: page.Kind, Name: name, Archived: page.Archived})
				seen[page.Slug] = true
			}
		}
	}
	return matches, nil
}
