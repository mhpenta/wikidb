package wiki

import (
	"context"
	"slices"
	"strings"
)

// maxSuggestions is how many near matches an error offers.
const maxSuggestions = 3

// closest returns the candidates that look most like target, best first. A
// candidate counts when it contains the target, is contained in it, or differs
// by only a few characters.
func closest(target string, candidates []string, limit int) []string {
	type scored struct {
		text  string
		score int
	}
	allowed := max(2, len(target)/3)
	var near []scored
	for _, candidate := range candidates {
		if candidate == target || candidate == "" {
			continue
		}
		score := editDistance(target, candidate)
		if strings.Contains(candidate, target) || strings.Contains(target, candidate) {
			score = min(score, 1)
		}
		if score <= allowed {
			near = append(near, scored{candidate, score})
		}
	}
	slices.SortStableFunc(near, func(a, b scored) int {
		if a.score != b.score {
			return a.score - b.score
		}
		return strings.Compare(a.text, b.text)
	})
	var out []string
	for _, candidate := range near {
		if len(out) == limit {
			break
		}
		if !slices.Contains(out, candidate.text) {
			out = append(out, candidate.text)
		}
	}
	return out
}

// editDistance counts the single-byte insertions, deletions and substitutions
// that turn a into b. Slugs and source keys are ASCII, so bytes are enough.
func editDistance(a, b string) int {
	previous := make([]int, len(b)+1)
	current := make([]int, len(b)+1)
	for j := range previous {
		previous[j] = j
	}
	for i := 1; i <= len(a); i++ {
		current[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			current[j] = min(previous[j]+1, current[j-1]+1, previous[j-1]+cost)
		}
		previous, current = current, previous
	}
	return previous[len(b)]
}

// suggestPages offers the slugs a caller may have meant by one that names no
// page. It looks for a page with that name, for slugs spelled almost the same
// in the same part of the wiki, and then for pages a search finds.
//
// Suggestions are a courtesy. A failure while looking for them is ignored, so
// it can never hide the error they are attached to.
func suggestPages(ctx context.Context, store WikiStore, slug string) []string {
	var found []string
	add := func(candidate string) {
		if candidate != slug && len(found) < maxSuggestions && !slices.Contains(found, candidate) {
			found = append(found, candidate)
		}
	}
	cut := strings.LastIndexByte(slug, '/') + 1
	name := NormalizeName(slug[cut:])
	if named, err := store.PagesByName(ctx, name); err == nil {
		for _, page := range named {
			add(page.Slug)
		}
	}
	if listed, err := store.ListPages(ctx, PageFilter{Prefix: slug[:cut], IncludeArchived: true}, ListRequest{Limit: 200}); err == nil {
		slugs := make([]string, len(listed.Items))
		for i, page := range listed.Items {
			slugs[i] = page.Slug
		}
		for _, candidate := range closest(slug, slugs, maxSuggestions) {
			add(candidate)
		}
	}
	if len(found) < maxSuggestions && name != "" {
		if hits, err := store.Search(ctx, name, PageFilter{}, ListRequest{Limit: maxSuggestions}); err == nil {
			for _, hit := range hits.Items {
				add(hit.Slug)
			}
		}
	}
	return found
}

// suggestSources offers the keys of sources and passages a caller may have
// meant. A key spelled "source/passage" is compared with the passages of that
// source: the spelling is only a convention, and here it is a hint.
func suggestSources(ctx context.Context, store WikiStore, key string, also []string) []string {
	keys := slices.Clone(also)
	if cut := strings.LastIndexByte(key, '/'); cut > 0 {
		if listed, err := store.Passages(ctx, key[:cut], ListRequest{Limit: 200}); err == nil {
			for _, passage := range listed.Items {
				keys = append(keys, passage.Key)
			}
		}
	}
	request := ListRequest{Limit: 200}
	for range 5 {
		listed, err := store.ListSources(ctx, request)
		if err != nil {
			break
		}
		for _, source := range listed.Items {
			keys = append(keys, source.Key)
		}
		if listed.NextCursor == "" {
			break
		}
		request.Cursor = listed.NextCursor
	}
	return closest(key, keys, maxSuggestions)
}
