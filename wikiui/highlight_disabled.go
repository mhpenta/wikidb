//go:build wikidb_nohighlight

package wikiui

func highlight(language, _ string) (string, string) {
	return language, ""
}
