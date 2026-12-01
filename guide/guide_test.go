package guide

import (
	"regexp"
	"strings"
	"testing"
)

func TestEveryTopicHasContent(t *testing.T) {
	entries, err := files.ReadDir("topics")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != len(topics) {
		t.Errorf("%d topic files and %d topics listed", len(entries), len(topics))
	}
	for _, topic := range Topics(true) {
		content, ok := Content(topic.Name)
		if !ok || !strings.HasPrefix(content, "# ") || topic.Summary == "" {
			t.Errorf("topic %s: found %v, summary %q", topic.Name, ok, topic.Summary)
		}
	}
	if _, ok := Content("no-such-topic"); ok {
		t.Error("an unknown topic should not be found")
	}
	if content, ok := Content(" Citing "); !ok || !strings.Contains(content, "put_source") {
		t.Error("a topic name is matched without regard to case or space")
	}
	if readers := Topics(false); len(readers) != 1 || readers[0].Name != "getting-started" {
		t.Errorf("topics for a reader: %+v", readers)
	}
}

// The guide names tools, and a tool it names must exist.
func TestTopicsNameRealTools(t *testing.T) {
	known := map[string]bool{
		"wiki_overview": true, "wiki_find": true, "wiki_read": true, "wiki_history": true,
		"wiki_edit_page": true, "wiki_change": true, "wiki_define": true,
	}
	named := regexp.MustCompile(`wiki_[a-z_]+`)
	for _, topic := range Topics(true) {
		content, _ := Content(topic.Name)
		for _, tool := range named.FindAllString(content, -1) {
			if !known[tool] {
				t.Errorf("topic %s names %s, which is not a tool", topic.Name, tool)
			}
		}
	}
}
