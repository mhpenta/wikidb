// Package wikiui renders wiki read models as embeddable Gomponents fragments.
// The host loads and authorizes the data, supplies URLs, and owns the page shell.
package wikiui

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mhpenta/wikidb/wiki"
	g "maragu.dev/gomponents"
	h "maragu.dev/gomponents/html"
)

//go:embed styles.css
var stylesheet string

// Stylesheet returns the optional CSS for Page and RevisionDiff. Its selectors
// are scoped to the components so a host can serve it alongside its own CSS.
func Stylesheet() string { return stylesheet }

// Links maps page and citation references to host routes. Section and locator
// may be empty.
//
// PageAttrs attaches extra attributes (such as HTMX hx-* attributes) to
// rendered page links. SourceNode, when non-nil, renders source and passage
// citations in place of the built-in citation popovers and source links.
// ResolveURL, when non-nil, transforms stored source and passage URIs before
// rendering popover action links (for example, turning a canonical production
// URL into a relative path in development). Returned URLs are still validated.
type Links struct {
	Page       func(slug, section string) string
	Source     func(key, locator string) string
	PageAttrs  func(slug, section string) []g.Node
	SourceNode func(key, locator, label string) g.Node
	ResolveURL func(rawURL string) string
}

func (l Links) page(slug, section, label string) g.Node {
	if l.Page != nil {
		var attrs []g.Node
		if l.PageAttrs != nil {
			attrs = l.PageAttrs(slug, section)
		}
		return link(l.Page(slug, section), label, attrs...)
	}
	return g.Text(label)
}

func (l Links) source(key, locator, label string) g.Node {
	if l.SourceNode != nil {
		return l.SourceNode(key, locator, label)
	}
	if l.Source != nil {
		return link(l.Source(key, locator), label)
	}
	return g.Text(label)
}

func link(href, label string, attrs ...g.Node) g.Node {
	if safeURL(href) {
		nodes := make(g.Group, 0, len(attrs)+2)
		nodes = append(nodes, h.Href(href))
		nodes = append(nodes, attrs...)
		nodes = append(nodes, g.Text(label))
		return h.A(nodes...)
	}
	return g.Text(label)
}

func safeURL(href string) bool {
	if href == "" || strings.TrimSpace(href) != href || strings.ContainsRune(href, '\\') {
		return false
	}
	u, err := url.Parse(href)
	if err != nil {
		return false
	}
	switch u.Scheme {
	case "":
		return u.Host == "" && u.Opaque == "" && !strings.HasPrefix(u.Path, "//")
	case "http", "https":
		return u.Host != ""
	default:
		return false
	}
}

// firstSafe returns the first of the URLs that can be linked to, or "".
func firstSafe(urls ...string) string {
	for _, href := range urls {
		if safeURL(href) {
			return href
		}
	}
	return ""
}

// PageHeading selects how the page title appears in the header.
type PageHeading uint8

const (
	// HeadingH1 renders the title as the main page heading (the default).
	HeadingH1 PageHeading = iota
	// HeadingH2 renders the title as a section heading in a host page.
	HeadingH2
	// HeadingNone omits the title when the host already displays it.
	HeadingNone
)

// Breadcrumb is an ancestor link shown above a page, such as a host's company
// wiki root when viewing a linked sub-page. The final item may omit Href to
// mark the current page.
type Breadcrumb struct {
	Label string
	Href  string
	Attrs []g.Node
}

// PageOptions configures the presentation of a PageView.
type PageOptions struct {
	Heading PageHeading
	// Embedded shows the update date inside the article and the revision
	// number and tags in its footer. With HeadingNone the host supplies the introduction.
	Embedded bool
	// Breadcrumbs lists ancestor links shown above the page header.
	Breadcrumbs []Breadcrumb
	// HideTOC omits the automatic "On this page" section list in the sidebar.
	HideTOC bool
	// Location formats RevisionCreatedAt in this time zone. Nil defaults to UTC.
	Location *time.Location
}

func (heading PageHeading) title(text string) g.Node {
	switch heading {
	case HeadingNone:
		return nil
	case HeadingH2:
		return h.H2(g.Text(text))
	default:
		return h.H1(g.Text(text))
	}
}

// Page renders a page with an h1 title and its sources, relations, and backlinks.
func Page(view wiki.PageView, links Links) g.Node {
	return PageWithOptions(view, links, PageOptions{})
}

// PageWithOptions renders a page with the host's presentation choices.
func PageWithOptions(view wiki.PageView, links Links, options PageOptions) g.Node {
	header, dateline, footer := pageMetadata(view, options)
	popovers := newCitationPopovers(view, links)
	prose, toc := parseMarkdown(view.Body, links, popovers)
	var sidebar g.Group
	if !options.HideTOC && !view.Truncated && len(toc) >= 2 {
		sidebar = append(sidebar, h.Nav(h.Class("kb-panel kb-toc"), h.Aria("label", "On this page"),
			h.H2(g.Text("On this page")),
			h.Ul(g.Map(toc, func(item tocItem) g.Node {
				return h.Li(
					g.If(item.level > 2, h.Class("kb-toc-sub")),
					h.A(h.Href("#"+item.id), g.Text(item.text)),
				)
			})),
		))
	}
	if len(view.Sources) > 0 || view.SourcesTruncated {
		// One entry for each document, numbered to match inline citation badges,
		// with the passages cited from it beneath.
		items := make(g.Group, 0, len(view.Sources))
		for i, source := range view.Sources {
			document := popovers.trigger(source.Key, "", source.Title)
			var passages g.Group
			for _, passage := range view.Passages {
				if passage.Source != source.Key {
					continue
				}
				passages = append(passages, h.Li(popovers.sidebarPassage(passage)))
			}
			items = append(items, h.Li(
				h.Span(h.Class("kb-source-entry"),
					h.Span(h.Class("kb-source-num"), h.Aria("hidden", "true"), g.Text(strconv.Itoa(i+1))),
					h.Span(h.Class("kb-source-body"), document, g.If(len(passages) > 0, h.Ul(h.Class("kb-passages"), passages))),
				),
			))
		}
		sidebar = append(sidebar, h.Section(h.Class("kb-panel"), h.H2(g.Text("Sources")),
			h.Ol(h.Class("kb-sources"), items),
			g.If(view.SourcesTruncated, h.P(h.Class("kb-muted"), g.Text("Some sources are omitted. Read a section to see its sources."))),
		))
	}
	if len(view.ExternalIDs) > 0 {
		sidebar = append(sidebar, h.Details(h.Class("kb-identifiers"),
			h.Summary(g.Text("Identifiers")),
			h.Ul(g.Map(view.ExternalIDs, func(id wiki.ExternalID) g.Node {
				return h.Li(h.Code(g.Text(id.String())), CopyButton("Copy ID", id.String()))
			})),
		))
	}
	if properties := pageProperties(view.Properties); properties != nil {
		sidebar = append(sidebar, properties)
	}
	if len(view.Relations) > 0 {
		sidebar = append(sidebar, h.Section(h.Class("kb-panel"), h.H2(g.Text("Relations")),
			h.Ul(g.Map(view.Relations, func(relation wiki.RelationView) g.Node {
				other := relation.To
				if other.Slug == view.Slug {
					other = relation.From
				}
				label := relation.Label
				if label == "" {
					label = relation.Type
				}
				var citations g.Group
				for _, cite := range relation.Citations {
					citations = append(citations, h.Li(popovers.citation(cite.Source, cite.Locator)))
				}
				return h.Li(
					h.Small(h.Class("kb-muted"), g.Text(strings.ReplaceAll(label, "_", " "))),
					h.Div(links.page(other.Slug, "", other.Title)),
					g.If(relation.Note != "", h.P(g.Text(relation.Note))),
					g.If(len(citations) > 0, h.Ul(h.Class("kb-inline-list"), citations)),
				)
			})),
			g.If(view.RelationsNext != "", h.P(h.Class("kb-muted"), g.Text("More relations are available."))),
		))
	}
	if len(view.Backlinks) > 0 {
		sidebar = append(sidebar, h.Section(h.Class("kb-panel"), h.H2(g.Textf("Backlinks (%d)", view.BacklinkCount)),
			h.Ul(g.Map(view.Backlinks, func(page wiki.PageSummary) g.Node {
				return h.Li(links.page(page.Slug, "", page.Title))
			})),
		))
	}
	if len(view.WantedLinks) > 0 {
		sidebar = append(sidebar, h.Section(h.Class("kb-panel"), h.H2(g.Text("Unresolved links")),
			h.Ul(g.Map(view.WantedLinks, func(slug string) g.Node { return h.Li(g.Text(slug)) })),
		))
	}
	layout := "kb-page"
	if len(sidebar) > 0 {
		layout += " kb-page-with-sidebar"
	}
	return h.Article(h.Class(layout),
		breadcrumbs(options.Breadcrumbs),
		header,
		h.Div(h.Class("kb-page-main"),
			dateline,
			g.If(view.RedirectedFrom != "", h.P(h.Class("kb-muted"), g.Textf("Redirected from %s", view.RedirectedFrom))),
			h.Div(h.Class("kb-prose"), prose),
			g.If(view.Truncated, h.Section(h.Class("kb-panel"), h.H2(g.Text("Sections")),
				h.Ul(g.Map(view.Outline, func(heading wiki.Heading) g.Node {
					return h.Li(links.page(view.Slug, strings.Repeat("#", heading.Level)+" "+heading.Text, heading.Text))
				})),
			)),
			footer,
		),
		g.If(len(sidebar) > 0, h.Aside(h.Class("kb-sidebar"), h.Aria("label", "Page details"), sidebar)),
		popovers.cards(),
	)
}

func breadcrumbs(items []Breadcrumb) g.Node {
	if len(items) == 0 {
		return nil
	}
	nodes := make(g.Group, 0, len(items))
	for i, item := range items {
		if safeURL(item.Href) {
			nodes = append(nodes, h.Li(link(item.Href, item.Label, item.Attrs...)))
			continue
		}
		nodes = append(nodes, h.Li(h.Span(g.If(i == len(items)-1, h.Aria("current", "page")), g.Text(item.Label))))
	}
	return h.Nav(h.Class("kb-breadcrumbs"), h.Aria("label", "Breadcrumb"), h.Ol(nodes))
}

// MissingPageOptions configures the not-found fragment rendered by MissingPage.
type MissingPageOptions struct {
	Heading PageHeading
	// Title overrides the default "Page not found" heading.
	Title string
	// Message overrides the default explanation naming the missing slug.
	Message string
	// Suggestions lists close-match slugs to offer as links. When empty and Err
	// is a *wiki.Error with a "suggestions" detail, those suggestions are used.
	Suggestions []string
	// Err optionally supplies a wiki error (such as from Service.Read) so
	// MissingPage can extract close-match suggestions automatically.
	Err error
	// BackLabel and BackHref add a return link (for example back to a company
	// wiki root). BackAttrs attaches extra attributes such as HTMX attributes.
	BackLabel string
	BackHref  string
	BackAttrs []g.Node
	// Breadcrumbs lists ancestor links shown above the missing page card.
	Breadcrumbs []Breadcrumb
}

// MissingPage renders an embeddable not-found state for a missing wiki page,
// with clickable close-match suggestions when available.
func MissingPage(slug string, links Links, options MissingPageOptions) g.Node {
	title := strings.TrimSpace(options.Title)
	if title == "" {
		title = "Page not found"
	}
	message := strings.TrimSpace(options.Message)
	if message == "" {
		if strings.TrimSpace(slug) != "" {
			message = fmt.Sprintf("No wiki page exists at %q.", strings.TrimSpace(slug))
		} else {
			message = "The requested wiki page could not be found."
		}
	}
	suggestions := options.Suggestions
	if len(suggestions) == 0 && options.Err != nil {
		var problem *wiki.Error
		if errors.As(options.Err, &problem) && problem.Details != nil {
			if raw, ok := problem.Details["suggestions"].([]string); ok {
				suggestions = raw
			}
		}
	}
	backLabel := strings.TrimSpace(options.BackLabel)
	if backLabel == "" {
		backLabel = "Back to wiki"
	}
	return h.Article(h.Class("kb-page kb-missing"),
		breadcrumbs(options.Breadcrumbs),
		h.Div(h.Class("kb-page-main kb-missing-card"),
			options.Heading.title(title),
			h.P(h.Class("kb-muted"), g.Text(message)),
			g.If(len(suggestions) > 0, h.Div(h.Class("kb-missing-suggestions"),
				h.P(h.Class("kb-muted"), g.Text("Close matches")),
				h.Ul(g.Map(suggestions, func(target string) g.Node {
					return h.Li(links.page(target, "", target))
				})),
			)),
			g.If(safeURL(options.BackHref), h.P(h.Class("kb-missing-actions"),
				link(options.BackHref, backLabel, options.BackAttrs...),
			)),
		),
	)
}

func pageMetadata(view wiki.PageView, options PageOptions) (header, dateline, footer g.Node) {
	title := options.Heading.title(view.Title)
	var tags, summary, date g.Node
	if len(view.Tags) > 0 {
		tags = h.Ul(h.Class("kb-tags"), h.Aria("label", "Tags"),
			g.Map(view.Tags, func(tag string) g.Node { return h.Li(g.Text(tag)) }))
	}
	if view.Summary != "" && (!options.Embedded || title != nil) {
		summary = h.P(h.Class("kb-page-summary"), g.Text(view.Summary))
	}
	if !view.RevisionCreatedAt.IsZero() {
		loc := options.Location
		if loc == nil {
			loc = time.UTC
		}
		at := view.RevisionCreatedAt.In(loc)
		date = h.Time(h.DateTime(at.Format(time.RFC3339)), g.Text(at.Format("Jan 2, 2006")))
	}
	historical := view.CurrentRevision > view.Revision
	if !options.Embedded {
		meta := strings.ReplaceAll(view.Kind, "_", " ") + fmt.Sprintf(" · Revision %d", view.Revision)
		if view.Archived {
			meta += " · Archived"
		}
		dateLabel := " · Last updated "
		if historical {
			meta += fmt.Sprintf(" · Latest revision %d", view.CurrentRevision)
			dateLabel = " · Revision dated "
		}
		return h.Header(h.Class("kb-page-header"),
			h.P(h.Class("kb-page-meta"), g.Text(meta), g.If(date != nil, g.Text(dateLabel)), date),
			title, summary, tags), nil, nil
	}

	if date != nil {
		label := "Last updated "
		if historical {
			label = "Revision dated "
		}
		dateline = h.P(h.Class("kb-page-updated"), g.Text(label), date)
	}
	if title != nil || view.Archived || historical {
		header = h.Header(h.Class("kb-page-header"),
			g.If(view.Archived, h.P(h.Class("kb-page-meta"), g.Text("Archived page"))),
			g.If(historical, h.P(h.Class("kb-page-meta"), g.Textf("Viewing revision %d · Latest revision %d", view.Revision, view.CurrentRevision))),
			title, summary)
	}
	return header, dateline, h.Footer(h.Class("kb-page-footer"), h.P(g.Textf("Revision %d", view.Revision)), tags)
}

func pageProperties(raw json.RawMessage) g.Node {
	var values map[string]json.RawMessage
	if json.Unmarshal(raw, &values) != nil || len(values) == 0 {
		return nil
	}
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return h.Section(h.Class("kb-panel"),
		h.Div(h.Class("kb-panel-heading"), h.H2(g.Text("Properties")), CopyButton("Copy JSON", string(raw))),
		g.El("dl", h.Class("kb-properties"), g.Map(keys, func(key string) g.Node {
			value := values[key]
			label := string(value)
			if len(value) > 0 && (value[0] == '{' || value[0] == '[') {
				label = fieldText(value)
				return g.Group{g.El("dt", g.Text(strings.ReplaceAll(key, "_", " "))), g.El("dd", h.Pre(g.Text(label)))}
			}
			if len(value) > 0 && value[0] == '"' {
				_ = json.Unmarshal(value, &label)
			}
			return g.Group{g.El("dt", g.Text(strings.ReplaceAll(key, "_", " "))), g.El("dd", g.Text(label))}
		})),
	)
}
