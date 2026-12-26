package wikiui

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/mhpenta/wikidb/markdown"
	"github.com/mhpenta/wikidb/wiki"
	g "maragu.dev/gomponents"
	h "maragu.dev/gomponents/html"
)

type citationKey struct {
	key     string
	locator string
}

// citationPopovers indexes a page's registered sources and passages so cited
// references open a lightweight native popover instead of navigating away.
type citationPopovers struct {
	slug          string
	links         Links
	sources       map[string]wiki.Source
	sourceIndex   map[string]int
	passages      map[string]wiki.PassageRecord
	passageList   []wiki.PassageRecord
	passageSuffix map[string]string
	ids           map[citationKey]string
	order         []citationKey
}

func newCitationPopovers(view wiki.PageView, links Links) *citationPopovers {
	p := &citationPopovers{
		slug:          view.Slug,
		links:         links,
		sources:       make(map[string]wiki.Source, len(view.Sources)),
		sourceIndex:   make(map[string]int, len(view.Sources)),
		passages:      make(map[string]wiki.PassageRecord, len(view.Passages)),
		passageList:   view.Passages,
		passageSuffix: make(map[string]string, len(view.Passages)),
		ids:           map[citationKey]string{},
	}
	for i, source := range view.Sources {
		p.sources[source.Key] = source
		p.sourceIndex[source.Key] = i + 1
	}
	counts := make(map[string]int, len(view.Sources))
	for _, passage := range view.Passages {
		p.passages[passage.Key] = passage
		p.passageSuffix[passage.Key] = passageLetters(counts[passage.Source])
		counts[passage.Source]++
	}
	return p
}

func passageLetters(n int) string {
	var letters []byte
	for {
		letters = append(letters, byte('a'+n%26))
		n = n/26 - 1
		if n < 0 {
			break
		}
	}
	for i, j := 0, len(letters)-1; i < j; i, j = i+1, j-1 {
		letters[i], letters[j] = letters[j], letters[i]
	}
	return string(letters)
}

func (p *citationPopovers) citationInfo(key, locator string) (fullLabel, badgeText string, highlight bool) {
	documentKey, location := key, locator
	var suffix string
	if passage, ok := p.passages[key]; ok {
		documentKey = passage.Source
		suffix = p.passageSuffix[key]
		highlight = p.resolveURL(passage.URI) != ""
		if location == "" {
			location = passage.Locator
		}
	}
	label := documentKey
	if source, ok := p.sources[documentKey]; ok {
		meta := parseSourceMetadata(source.Metadata)
		if short := strings.TrimSpace(meta.ShortTitle); short != "" {
			label = short
		} else if source.Title != "" {
			label = source.Title
		}
	}
	if location != "" {
		label += ", " + location
	}
	if index := p.sourceIndex[documentKey]; index > 0 {
		badgeText = strconv.Itoa(index) + suffix
	}
	return label, badgeText, highlight
}

// citation renders one inline citation reference. Registered sources render as
// compact numbered badges (1, 1a, 1b) matching the Sources list, with the full
// title and locator in the tooltip and popover. Passages with a direct highlight
// link carry a highlight indicator. Custom SourceNode hooks receive the full
// descriptive label.
func (p *citationPopovers) citation(key, locator string) g.Node {
	label, badgeText, highlight := p.citationInfo(key, locator)
	if p.links.SourceNode == nil && badgeText != "" {
		return p.badge(key, locator, badgeText, label, highlight)
	}
	return p.trigger(key, locator, label)
}

// citations renders a Markdown citation group such as [@a; @b]. When every
// item is a compact numbered badge, the badges are rendered directly without
// outer brackets so they never split awkwardly across lines.
func (p *citationPopovers) citations(cited []markdown.Citation) g.Node {
	allBadges := p.links.SourceNode == nil && len(cited) > 0
	if allBadges {
		for _, cite := range cited {
			if _, badgeText, _ := p.citationInfo(cite.Key, cite.Locator); badgeText == "" {
				allBadges = false
				break
			}
		}
	}
	if allBadges {
		nodes := make(g.Group, 0, len(cited))
		for _, cite := range cited {
			label, badgeText, highlight := p.citationInfo(cite.Key, cite.Locator)
			nodes = append(nodes, p.badge(cite.Key, cite.Locator, badgeText, label, highlight))
		}
		return h.Span(h.Class("kb-citation"), nodes)
	}
	nodes := g.Group{g.Text("[")}
	for i, cite := range cited {
		if i > 0 {
			nodes = append(nodes, g.Text("; "))
		}
		nodes = append(nodes, p.citation(cite.Key, cite.Locator))
	}
	nodes = append(nodes, g.Text("]"))
	return h.Span(h.Class("kb-citation"), nodes)
}

func (p *citationPopovers) badge(key, locator, badgeText, fullLabel string, highlight bool) g.Node {
	id := p.register(key, locator)
	class := "kb-cite-trigger kb-cite-badge"
	tooltip := fullLabel
	ariaLabel := fmt.Sprintf("Citation %s: %s", badgeText, fullLabel)
	if highlight {
		class += " kb-cite-highlight"
		tooltip += " · Highlighted passage"
		ariaLabel = fmt.Sprintf("Citation %s (highlighted passage): %s", badgeText, fullLabel)
	}
	return h.Button(
		h.Type("button"),
		h.Class(class),
		g.Attr("popovertarget", id),
		h.Title(tooltip),
		h.Aria("label", ariaLabel),
		g.Text(badgeText),
	)
}

func (p *citationPopovers) sidebarPassage(passage wiki.PassageRecord) g.Node {
	trigger := p.trigger(passage.Key, "", passage.Locator)
	if p.links.SourceNode != nil {
		return trigger
	}
	tagClass := "kb-passage-tag"
	if p.resolveURL(passage.URI) != "" {
		tagClass += " kb-cite-highlight"
	}
	return h.Span(h.Class("kb-passage-entry"),
		h.Span(h.Class(tagClass), h.Aria("hidden", "true"), g.Text(p.passageSuffix[passage.Key])),
		trigger,
	)
}

// trigger renders a citation reference. A host SourceNode wins; otherwise a
// source or passage present on the page opens a native popover, and anything
// else falls back to a plain link or text.
func (p *citationPopovers) trigger(key, locator, label string) g.Node {
	if p.links.SourceNode != nil {
		return p.links.SourceNode(key, locator, label)
	}
	if _, ok := p.passages[key]; !ok {
		if _, ok := p.sources[key]; !ok {
			return p.links.source(key, locator, label)
		}
	}
	id := p.register(key, locator)
	return h.Button(
		h.Type("button"),
		h.Class("kb-cite-trigger"),
		g.Attr("popovertarget", id),
		g.Text(label),
	)
}

func (p *citationPopovers) register(key, locator string) string {
	k := citationKey{key: key, locator: locator}
	if id, ok := p.ids[k]; ok {
		return id
	}
	sum := sha256.Sum256([]byte(p.slug + "\x00" + key + "\x00" + locator))
	id := "kb-cite-" + hex.EncodeToString(sum[:6])
	p.ids[k] = id
	p.order = append(p.order, k)
	return id
}

// cards returns the popover cards registered while building the page body and
// sidebar, or nil if none were registered.
func (p *citationPopovers) cards() g.Node {
	if len(p.order) == 0 {
		return nil
	}
	cards := make(g.Group, 0, len(p.order))
	for _, k := range p.order {
		cards = append(cards, p.card(p.ids[k], k.key, k.locator))
	}
	return h.Div(h.Class("kb-popovers"), cards)
}

func (p *citationPopovers) card(id, key, locator string) g.Node {
	var detailsURL string
	if p.links.Source != nil {
		detailsURL = firstSafe(p.links.Source(key, locator))
	}
	if passage, ok := p.passages[key]; ok {
		return p.passageCard(id, passage, locator, detailsURL)
	}
	return p.sourceCard(id, p.sources[key], locator, detailsURL)
}

func (p *citationPopovers) resolveURL(raw string) string {
	if raw == "" {
		return ""
	}
	if p.links.ResolveURL != nil {
		raw = p.links.ResolveURL(raw)
	}
	return firstSafe(raw)
}

type sourceMetadata struct {
	ShortTitle  string `json:"short_title"`
	Type        string `json:"type"`
	Form        string `json:"form"`
	FilingType  string `json:"filing_type"`
	PublishedOn string `json:"published_on"`
	FiledOn     string `json:"filed_on"`
	FilingDate  string `json:"filing_date"`
	Date        string `json:"date"`
	Summary     string `json:"summary"`
	Excerpt     string `json:"excerpt"`
}

func parseSourceMetadata(raw json.RawMessage) sourceMetadata {
	var meta sourceMetadata
	if len(raw) == 0 {
		return meta
	}
	_ = json.Unmarshal(raw, &meta)
	return meta
}

func (m sourceMetadata) badge(fallback string) string {
	for _, raw := range []string{m.Form, m.FilingType} {
		if s := strings.TrimSpace(raw); s != "" {
			return s
		}
	}
	if s := strings.TrimSpace(m.Type); s != "" {
		s = strings.ReplaceAll(strings.ReplaceAll(s, "_", " "), "-", " ")
		if r, size := utf8.DecodeRuneInString(s); size > 0 {
			return string(unicode.ToUpper(r)) + s[size:]
		}
	}
	return fallback
}

func (m sourceMetadata) dateNode() g.Node {
	var raw string
	for _, candidate := range []string{m.PublishedOn, m.FiledOn, m.FilingDate, m.Date} {
		if s := strings.TrimSpace(candidate); s != "" {
			raw = s
			break
		}
	}
	if raw == "" {
		return nil
	}
	for _, layout := range []string{"2006-01-02", time.RFC3339} {
		if t, err := time.Parse(layout, raw); err == nil {
			return h.Time(h.Class("kb-popover-date"), h.DateTime(raw), g.Text(t.Format("Jan 2, 2006")))
		}
	}
	return h.Span(h.Class("kb-popover-date"), g.Text(raw))
}

func (p *citationPopovers) passageCard(id string, passage wiki.PassageRecord, locator, detailsURL string) g.Node {
	doc, hasDoc := p.sources[passage.Source]
	title := passage.Source
	var meta sourceMetadata
	if hasDoc {
		if doc.Title != "" {
			title = doc.Title
		}
		meta = parseSourceMetadata(doc.Metadata)
	}
	passageURL := p.resolveURL(passage.URI)
	var docURL string
	if hasDoc {
		docURL = p.resolveURL(doc.URI)
	}
	locatorText := passage.Locator
	if locator != "" && locator != passage.Locator {
		if locatorText != "" {
			locatorText += " · "
		}
		locatorText += "Cited at " + locator
	}
	actions := g.Group{CopyButton("Copy key", passage.Key)}
	if passage.Quote != "" {
		actions = append(actions, CopyButton("Copy quote", passage.Quote))
	}
	if passageURL != "" {
		actions = append(actions, popoverButton("Open passage", passageURL, true))
	}
	if docURL != "" {
		actions = append(actions, popoverButton("Open document", docURL, passageURL == ""))
	}
	if detailsURL != "" {
		actions = append(actions, h.A(h.Class("kb-popover-details"), h.Href(detailsURL), g.Text("Details")))
	}
	var badgeText string
	if index := p.sourceIndex[passage.Source]; index > 0 {
		badgeText = strconv.Itoa(index) + p.passageSuffix[passage.Key]
	}
	return h.Div(
		h.ID(id),
		g.Attr("popover", "auto"),
		h.Class("kb-popover"),
		popoverHeader(id, badgeText, passageURL != "", meta.badge("Passage"), meta.dateNode()),
		h.P(h.Class("kb-popover-title"), g.Text(title)),
		g.If(locatorText != "", h.P(h.Class("kb-popover-locator"), g.Text(locatorText))),
		g.If(passage.Quote != "", h.BlockQuote(h.Class("kb-popover-quote"),
			g.If(passage.Prefix != "", h.Span(h.Class("kb-muted"), g.Text(passage.Prefix))),
			h.Mark(g.Text(passage.Quote)),
			g.If(passage.Suffix != "", h.Span(h.Class("kb-muted"), g.Text(passage.Suffix))),
		)),
		g.If(passage.ExternalRef != "", h.P(h.Class("kb-popover-note"), g.Text("Reference: "+passage.ExternalRef))),
		g.If(passageURL == "" && docURL != "", h.P(h.Class("kb-popover-note"), g.Text("No direct link to this passage. Open the document and go to the locator."))),
		h.Div(h.Class("kb-popover-actions"), actions),
	)
}

func (p *citationPopovers) sourceCard(id string, source wiki.Source, locator, detailsURL string) g.Node {
	meta := parseSourceMetadata(source.Metadata)
	docURL := p.resolveURL(source.URI)
	actions := g.Group{CopyButton("Copy key", source.Key)}
	if docURL != "" {
		actions = append(actions, popoverButton("Open source", docURL, true))
	}
	if detailsURL != "" {
		actions = append(actions, h.A(h.Class("kb-popover-details"), h.Href(detailsURL), g.Text("Details")))
	}
	var excerpt g.Node
	if locator != "" {
		for _, passage := range p.passageList {
			if passage.Source == source.Key && passage.Quote != "" && strings.EqualFold(strings.TrimSpace(passage.Locator), strings.TrimSpace(locator)) {
				actions = append(actions, CopyButton("Copy quote", passage.Quote))
				excerpt = h.BlockQuote(h.Class("kb-popover-quote"),
					g.If(passage.Prefix != "", h.Span(h.Class("kb-muted"), g.Text(passage.Prefix))),
					h.Mark(g.Text(passage.Quote)),
					g.If(passage.Suffix != "", h.Span(h.Class("kb-muted"), g.Text(passage.Suffix))),
				)
				break
			}
		}
	}
	if excerpt == nil {
		if q := strings.TrimSpace(meta.Excerpt); q != "" {
			actions = append(actions, CopyButton("Copy quote", meta.Excerpt))
			excerpt = h.BlockQuote(h.Class("kb-popover-quote"), g.Text(q))
		} else if s := strings.TrimSpace(meta.Summary); s != "" {
			excerpt = h.P(h.Class("kb-popover-summary"), g.Text(s))
		}
	}
	var badgeText string
	if index := p.sourceIndex[source.Key]; index > 0 {
		badgeText = strconv.Itoa(index)
	}
	return h.Div(
		h.ID(id),
		g.Attr("popover", "auto"),
		h.Class("kb-popover"),
		popoverHeader(id, badgeText, false, meta.badge("Source"), meta.dateNode()),
		h.P(h.Class("kb-popover-title"), g.Text(source.Title)),
		g.If(locator != "", h.P(h.Class("kb-popover-locator"), g.Text(locator))),
		excerpt,
		g.If(source.Version != "", h.P(h.Class("kb-popover-note"), g.Text("Version: "+source.Version))),
		h.Div(h.Class("kb-popover-actions"), actions),
	)
}

func popoverHeader(id, badgeText string, highlight bool, badge string, date g.Node) g.Node {
	numClass := "kb-source-num"
	if highlight {
		numClass += " kb-cite-highlight"
	}
	return h.Div(
		h.Class("kb-popover-header"),
		h.Div(
			h.Class("kb-popover-eyebrow"),
			g.If(badgeText != "", h.Span(h.Class(numClass), h.Aria("hidden", "true"), g.Text(badgeText))),
			g.If(badge != "", h.Span(h.Class("kb-popover-badge"), g.Text(badge))),
			date,
		),
		h.Button(
			h.Type("button"),
			h.Class("kb-popover-close"),
			g.Attr("popovertarget", id),
			g.Attr("popovertargetaction", "hide"),
			h.Aria("label", "Close"),
			g.Text("×"),
		),
	)
}

func popoverButton(label, href string, primary bool) g.Node {
	class := "kb-popover-button"
	if primary {
		class += " kb-popover-button-primary"
	}
	return h.A(
		h.Class(class),
		h.Href(href),
		h.Target("_blank"),
		h.Rel("noopener noreferrer"),
		g.Text(label),
	)
}
