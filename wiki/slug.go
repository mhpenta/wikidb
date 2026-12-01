package wiki

import (
	"fmt"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// MaxSlugLength is the most bytes a slug can have.
const MaxSlugLength = 200

// MaxLinkTargetBytes is the most bytes a link target can have when indexed.
// It fits any valid slug or 200-rune title while staying well below database
// B-tree index row limits.
const MaxLinkTargetBytes = MaxSlugLength * 4

// ValidSlug reports whether a slug can address a page.
//
// A slug is one or more parts separated by "/", as in "companies/acme". Each
// part is made of lower-case letters, digits and - _ . and begins and ends with
// a letter or a digit. The rule is narrow on purpose: an agent can tell whether
// two slugs are the same by looking at them.
func ValidSlug(slug string) bool {
	if slug == "" || len(slug) > MaxSlugLength {
		return false
	}
	for _, part := range strings.Split(slug, "/") {
		if part == "" || !isSlugEdge(part[0]) || !isSlugEdge(part[len(part)-1]) {
			return false
		}
		for i := 0; i < len(part); i++ {
			if c := part[i]; !isSlugEdge(c) && c != '-' && c != '_' && c != '.' {
				return false
			}
		}
	}
	return true
}

func isSlugEdge(c byte) bool { return (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') }

// Slugify turns text such as a title into a valid slug: "Société Générale"
// becomes "societe-generale". A "/" in the text still separates parts. The
// result is empty when the text has no letters or digits to keep.
func Slugify(text string) string {
	var parts []string
	for _, part := range strings.Split(text, "/") {
		var b strings.Builder
		gap := false
		// Decomposing first lets an accented letter keep its base letter.
		for _, r := range norm.NFD.String(strings.ToLower(part)) {
			switch {
			case unicode.Is(unicode.Mn, r):
			case r < unicode.MaxASCII && isSlugEdge(byte(r)):
				if gap && b.Len() > 0 {
					b.WriteByte('-')
				}
				gap = false
				b.WriteRune(r)
			default:
				gap = true
			}
		}
		if b.Len() > 0 {
			parts = append(parts, b.String())
		}
	}
	slug := strings.Join(parts, "/")
	if len(slug) > MaxSlugLength {
		slug = strings.TrimRight(slug[:MaxSlugLength], "-/")
	}
	return slug
}

// checkSlug refuses a slug that is not valid, and offers one that is.
func checkSlug(slug string) error {
	if ValidSlug(slug) {
		return nil
	}
	refused := &Error{
		Code:    CodeValidationFailed,
		Message: fmt.Sprintf(`%q cannot be a slug. A slug is made of lower-case letters, digits and - _ . in parts separated by /, such as "companies/acme"`, slug),
	}
	if suggestion := Slugify(slug); suggestion != "" {
		refused.Message += fmt.Sprintf(". Try %q", suggestion)
		refused.Details = map[string]any{"suggestion": suggestion}
	}
	return refused
}
