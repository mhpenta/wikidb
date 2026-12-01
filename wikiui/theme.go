package wikiui

import (
	"strings"

	g "maragu.dev/gomponents"
	h "maragu.dev/gomponents/html"
)

// Theme holds the visual tokens that Stylesheet reads through CSS custom
// properties. Zero fields fall back to the default stylesheet values.
//
// Hosts that switch themes client-side (such as a Tailwind ".dark" class on
// <html>) can emit rules with CSS, e.g. light.CSS(".kb-page, .kb-diff") and
// dark.CSS(".dark .kb-page, .dark .kb-diff"). Hosts without a strict inline
// style CSP can also attach a Theme to a wrapper element with Style.
type Theme struct {
	Ink           string // primary text (--kb-ink)
	Muted         string // secondary and metadata text (--kb-muted)
	Paper         string // card surface (--kb-paper)
	PopoverBg     string // elevated popover surface (--kb-popover-bg)
	Backdrop      string // popover backdrop scrim (--kb-backdrop)
	Border        string // borders and rules (--kb-border)
	Link          string // links, citation triggers, and primary buttons (--kb-link)
	OnLink        string // text on primary buttons (--kb-on-link)
	Tint          string // subtle fills: tags, table headers, code blocks (--kb-tint)
	Mark          string // highlighted citation quote (--kb-mark)
	Highlight     string // highlight indicator dot on linked passage badges (--kb-highlight)
	Font          string // body font stack (--kb-font)
	HeadingFont   string // heading font stack (--kb-heading-font)
	DiffAddInk    string // added diff line text (--kb-diff-add-ink)
	DiffAddBg     string // added diff line background (--kb-diff-add-bg)
	DiffRemoveInk string // removed diff line text (--kb-diff-remove-ink)
	DiffRemoveBg  string // removed diff line background (--kb-diff-remove-bg)
	DiffHunkInk   string // diff hunk header text (--kb-diff-hunk-ink)
	DiffHunkBg    string // diff hunk header background (--kb-diff-hunk-bg)
}

// DefaultTheme returns the built-in light palette.
func DefaultTheme() Theme {
	return Theme{
		Ink:           "#252922",
		Muted:         "#575e54",
		Paper:         "#fffefa",
		PopoverBg:     "#fffefa",
		Backdrop:      "rgb(20 26 22 / .32)",
		Border:        "#dce2d9",
		Link:          "#1e624c",
		OnLink:        "#fffefa",
		Tint:          "#edf2ec",
		Mark:          "#fff3b8",
		Highlight:     "#d97706",
		Font:          `"Inter", system-ui, sans-serif`,
		HeadingFont:   `"Instrument Serif", Georgia, serif`,
		DiffAddInk:    "#14513b",
		DiffAddBg:     "#def0e3",
		DiffRemoveInk: "#832c31",
		DiffRemoveBg:  "#fae4e3",
		DiffHunkInk:   "#394e64",
		DiffHunkBg:    "#e6edf4",
	}
}

// DarkTheme returns a neutral dark palette suited to dark zinc/slate shells.
func DarkTheme() Theme {
	return Theme{
		Ink:           "#f4f4f5",
		Muted:         "#a1a1aa",
		Paper:         "#18181b",
		PopoverBg:     "#222226",
		Backdrop:      "rgb(0 0 0 / .72)",
		Border:        "#3f3f46",
		Link:          "#60a5fa",
		OnLink:        "#09090b",
		Tint:          "#27272a",
		Mark:          "#451a03",
		Highlight:     "#f59e0b",
		Font:          `"Inter", system-ui, sans-serif`,
		HeadingFont:   `"Instrument Serif", Georgia, serif`,
		DiffAddInk:    "#86efac",
		DiffAddBg:     "#052e16",
		DiffRemoveInk: "#fca5a5",
		DiffRemoveBg:  "#450a0a",
		DiffHunkInk:   "#93c5fd",
		DiffHunkBg:    "#172554",
	}
}

// CSS returns a stylesheet rule setting every non-empty token on selector.
// Unsafe values containing braces, semicolons, or line breaks are ignored.
func (t Theme) CSS(selector string) string {
	decls := t.declarations()
	if len(decls) == 0 || !safeSelector(selector) {
		return ""
	}
	return selector + " { " + strings.Join(decls, "; ") + "; }\n"
}

// Style returns an inline style attribute setting every non-empty token.
func (t Theme) Style() g.Node {
	decls := t.declarations()
	if len(decls) == 0 {
		return nil
	}
	return h.Style(strings.Join(decls, "; "))
}

func (t Theme) declarations() []string {
	pairs := [][2]string{
		{"--kb-ink", t.Ink},
		{"--kb-muted", t.Muted},
		{"--kb-paper", t.Paper},
		{"--kb-popover-bg", t.PopoverBg},
		{"--kb-backdrop", t.Backdrop},
		{"--kb-border", t.Border},
		{"--kb-link", t.Link},
		{"--kb-on-link", t.OnLink},
		{"--kb-tint", t.Tint},
		{"--kb-mark", t.Mark},
		{"--kb-highlight", t.Highlight},
		{"--kb-font", t.Font},
		{"--kb-heading-font", t.HeadingFont},
		{"--kb-diff-add-ink", t.DiffAddInk},
		{"--kb-diff-add-bg", t.DiffAddBg},
		{"--kb-diff-remove-ink", t.DiffRemoveInk},
		{"--kb-diff-remove-bg", t.DiffRemoveBg},
		{"--kb-diff-hunk-ink", t.DiffHunkInk},
		{"--kb-diff-hunk-bg", t.DiffHunkBg},
	}
	var out []string
	for _, pair := range pairs {
		value := strings.TrimSpace(pair[1])
		if value == "" || !safeCSSValue(value) {
			continue
		}
		out = append(out, pair[0]+": "+value)
	}
	return out
}

func safeCSSValue(value string) bool {
	return !strings.ContainsAny(value, ";{}\r\n<>")
}

func safeSelector(selector string) bool {
	selector = strings.TrimSpace(selector)
	return selector != "" && !strings.ContainsAny(selector, "{};\r\n<>")
}
