package wiki

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestSlugs(t *testing.T) {
	for _, slug := range []string{"acme", "companies/acme", "a/b/c", "assets/north-field_2", "v1.2", "2025"} {
		if !ValidSlug(slug) {
			t.Errorf("%q should be a valid slug", slug)
		}
	}
	for _, slug := range []string{
		"", "Acme", "companies/Acme", "/acme", "acme/", "a//b", "a b", "-acme", "acme-", "a/.b", "..", "a/../b",
		"café", "a?b", "a#b", "a|b", strings.Repeat("a", MaxSlugLength+1),
	} {
		if ValidSlug(slug) {
			t.Errorf("%q should not be a valid slug", slug)
		}
	}
	for text, want := range map[string]string{
		"North Field":                           "north-field",
		"Companies/Acme Corp.":                  "companies/acme-corp",
		"  Société Générale  ":                  "societe-generale",
		"Adjusted EBITDA (industry convention)": "adjusted-ebitda-industry-convention",
		"a//b/":                                 "a/b",
		"jv_partner":                            "jv-partner",
		"???":                                   "",
		"日本":                                    "",
	} {
		got := Slugify(text)
		if got != want {
			t.Errorf("Slugify(%q) = %q, want %q", text, got, want)
		}
		if got != "" && !ValidSlug(got) {
			t.Errorf("Slugify(%q) = %q, which is not a valid slug", text, got)
		}
	}
	if long := Slugify(strings.Repeat("word ", 100)); !ValidSlug(long) {
		t.Errorf("a long title should still give a valid slug, got %q", long)
	}
}

func TestDiffLines(t *testing.T) {
	before := "one\ntwo\nthree\nfour\nfive\nsix\nseven\neight\nnine\nten\n"
	after := "one\ntwo\nTHREE\nfour\nfive\nsix\nseven\neight\nnine\nten\neleven\n"
	diff, truncated := diffLines(before, after, 1, 100)
	want := "@@ -2,3 +2,3 @@\n two\n-three\n+THREE\n four\n@@ -10,1 +10,2 @@\n ten\n+eleven\n"
	if diff != want || truncated {
		t.Errorf("got (truncated %v):\n%s\nwant:\n%s", truncated, diff, want)
	}

	if diff, truncated := diffLines(before, before, 2, 100); diff != "" || truncated {
		t.Errorf("equal texts should have no diff, got %q", diff)
	}
	if diff, _ := diffLines("", "a\nb\n", 2, 100); diff != "@@ -1,0 +1,2 @@\n+a\n+b\n" {
		t.Errorf("from nothing: %q", diff)
	}
	if diff, _ := diffLines("a\nb\n", "", 2, 100); diff != "@@ -1,2 +1,0 @@\n-a\n-b\n" {
		t.Errorf("to nothing: %q", diff)
	}

	// The result is bounded in lines and in the length of each line.
	var old, updated []string
	for i := range 200 {
		old = append(old, fmt.Sprintf("line %d", i))
		updated = append(updated, fmt.Sprintf("LINE %d", i))
	}
	diff, truncated = diffLines(strings.Join(old, "\n"), strings.Join(updated, "\n"), 2, 10)
	if lines := strings.Count(diff, "\n"); !truncated || lines != 11 {
		t.Errorf("got %d lines, truncated %v", lines, truncated)
	}
	diff, truncated = diffLines("short", strings.Repeat("é", 500), 0, 10)
	if !truncated || len(diff) > 2*maxDiffLineBytes || !strings.Contains(diff, "...") || !strings.HasSuffix(diff, "\n") || strings.ContainsRune(diff, '�') {
		t.Errorf("a long line should be cut on a character: %d bytes, truncated %t", len(diff), truncated)
	}
}

// Whatever the two texts, applying the diff's lines to the first gives the
// second.
func TestDiffOpsRebuildBothTexts(t *testing.T) {
	texts := [][]string{
		nil, {"a"}, {"a", "b", "c"}, {"a", "x", "c"}, {"x", "a", "b", "c", "y"}, {"c", "b", "a"}, {"a", "a", "a"}, {"b", "a", "b", "a"},
	}
	for _, a := range texts {
		for _, b := range texts {
			var first, second []string
			for _, op := range diffOps(a, b) {
				if op.kind != '+' {
					first = append(first, op.line)
				}
				if op.kind != '-' {
					second = append(second, op.line)
				}
			}
			if !slices.Equal(first, a) || !slices.Equal(second, b) {
				t.Errorf("diff of %v and %v rebuilds %v and %v", a, b, first, second)
			}
		}
	}
}

func TestClosest(t *testing.T) {
	keys := []string{"acme-10k-2025", "acme-10k-2024", "borealis-ar-2025", "acme-10q-2025-q1", "x"}
	if got := closest("acme-10k-2023", keys, 3); !slices.Equal(got, []string{"acme-10k-2024", "acme-10k-2025"}) {
		t.Errorf("got %v", got)
	}
	if got := closest("acme-10k", keys, 3); !slices.Equal(got, []string{"acme-10k-2024", "acme-10k-2025"}) {
		t.Errorf("a key that starts the same should match: %v", got)
	}
	if got := closest("zzz", keys, 3); len(got) != 0 {
		t.Errorf("nothing is close to zzz: %v", got)
	}
	if got := closest("acme-10k-2025", keys, 1); !slices.Equal(got, []string{"acme-10k-2024"}) {
		t.Errorf("the target itself is never offered: %v", got)
	}
	if editDistance("kitten", "sitting") != 3 || editDistance("", "abc") != 3 || editDistance("abc", "abc") != 0 {
		t.Error("editDistance is wrong")
	}
}
