package wikiview

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mhpenta/wikidb/wiki"
	"github.com/mhpenta/wikidb/wikiui"
	g "maragu.dev/gomponents"
	h "maragu.dev/gomponents/html"
)

const viewerPageSize = 30

func (v *viewer) home(w http.ResponseWriter, r *http.Request) {
	overview, err := v.service.Overview(r.Context(), v.wiki.Slug)
	if err != nil {
		v.problem(w, r, err)
		return
	}
	pages := 0
	for _, count := range overview.Stats.Pages {
		pages += count
	}
	stats := h.Nav(h.Class("view-metrics"), h.Aria("label", "Wiki totals"),
		metric(pages, "Pages", v.base+"/browse"),
		metric(overview.Stats.Sources, "Sources", ""),
		metric(overview.Stats.Relations, "Current relations", ""),
	)
	var home g.Node
	if overview.Home.Missing {
		home = h.Section(h.Class("view-card"), h.H1(g.Text(v.wiki.Name)),
			h.P(g.Text("This wiki has no home page yet.")), h.A(h.Href(v.base+"/browse"), g.Text("Browse pages")),
		)
	} else {
		page, err := v.service.Read(r.Context(), v.wiki.Slug, wiki.ReadRequest{Page: overview.Home.Slug, Full: true})
		if err != nil {
			v.problem(w, r, err)
			return
		}
		home = g.Group{
			h.Div(h.Class("view-actions"), wikiui.CopyButton("Copy Markdown", page.Body)),
			wikiui.Page(page, v.links()),
		}
	}
	kinds := make([]string, 0, len(overview.Stats.Pages))
	for kind := range overview.Stats.Pages {
		kinds = append(kinds, kind)
	}
	slices.Sort(kinds)
	v.render(w, http.StatusOK, "Overview", "home", stats, home,
		g.If(len(kinds) > 0, h.Nav(h.Class("view-kind-links"), h.Aria("label", "Page kinds"),
			g.Map(kinds, func(kind string) g.Node {
				return h.A(h.Href(v.link("/browse", url.Values{"kind": {kind}})),
					g.Textf("%s (%d)", readableKind(kind), overview.Stats.Pages[kind]))
			}),
		)),
	)
}

func metric(count int, label, href string) g.Node {
	content := g.Group{h.Strong(g.Text(strconv.Itoa(count))), h.Span(g.Text(label))}
	if href != "" {
		return h.A(h.Class("view-metric"), h.Href(href), content)
	}
	return h.Div(h.Class("view-metric"), content)
}

func readableKind(kind string) string { return strings.ReplaceAll(kind, "_", " ") }

func (v *viewer) findPages(ctx context.Context, term, kind, tag, cursor string) (wiki.FindResult, error) {
	// A registered ID is exact. If there is no match, keep searching the text,
	// since a colon can also appear in a title or passage.
	scheme, value, hasID := strings.Cut(strings.TrimSpace(term), ":")
	if hasID && scheme != "" && !strings.ContainsAny(scheme, " \t\r\n") && strings.TrimSpace(value) != "" {
		result, err := v.service.Find(ctx, v.wiki.Slug, wiki.FindRequest{
			ExternalID: wiki.ExternalID{Scheme: scheme, Value: value},
		})
		if err != nil {
			return wiki.FindResult{}, err
		}
		if len(result.Pages) > 0 {
			match := result.Pages[0]
			if match.Archived || (kind != "" && match.Kind != kind) {
				return wiki.FindResult{}, nil
			}
			if tag != "" {
				page, err := v.service.Read(ctx, v.wiki.Slug, wiki.ReadRequest{Page: match.Slug})
				if err != nil || !slices.Contains(page.Tags, tag) {
					return wiki.FindResult{}, err
				}
			}
			return result, nil
		}
	}
	return v.service.Find(ctx, v.wiki.Slug, wiki.FindRequest{
		Query: term, PageFilter: wiki.PageFilter{Kind: kind, Tag: tag},
		ListRequest: wiki.ListRequest{Limit: viewerPageSize, Cursor: cursor},
	})
}

func (v *viewer) browse(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	term, kind, tag := query.Get("q"), query.Get("kind"), query.Get("tag")
	result, err := v.findPages(r.Context(), term, kind, tag, query.Get("cursor"))
	if err != nil {
		v.problem(w, r, err)
		return
	}
	overview, err := v.service.Overview(r.Context(), v.wiki.Slug)
	if err != nil {
		v.problem(w, r, err)
		return
	}
	form := h.Form(h.Class("view-filters"), h.Method("get"), h.Action(v.base+"/browse"),
		h.Label(h.For("q"), g.Text("Search pages"),
			h.Input(h.ID("q"), h.Type("search"), h.Name("q"), h.Value(term), h.Placeholder("Text or ID (e.g. ticker:ABC)"))),
		h.Label(h.For("kind"), g.Text("Page kind"),
			h.Select(h.ID("kind"), h.Name("kind"),
				h.Option(h.Value(""), g.Text("All kinds")),
				g.Map(overview.PageKinds, func(item wiki.PageKind) g.Node {
					return h.Option(h.Value(item.Name), g.If(item.Name == kind, h.Selected()), g.Text(readableKind(item.Name)))
				}),
			),
		),
		h.Label(h.For("tag"), g.Text("Tag"),
			h.Input(h.ID("tag"), h.Name("tag"), h.Value(tag), h.Placeholder("e.g. under-construction"))),
		h.Button(h.Type("submit"), g.Text("Search")),
	)
	var next g.Node
	if result.NextCursor != "" {
		query.Set("cursor", result.NextCursor)
		next = h.A(h.Class("view-button"), h.Href(v.link("/browse", query)), g.Text("Next results"))
	}
	v.render(w, http.StatusOK, "Pages", "browse", h.H1(h.Class("view-title"), g.Text("Pages")), form,
		g.If(len(result.Pages) == 0, h.P(h.Class("view-card"), g.Text("No pages match these filters."))),
		h.Ul(h.Class("view-results"), g.Map(result.Pages, func(page wiki.FoundPage) g.Node {
			return h.Li(h.Class("view-card"),
				h.P(h.Class("view-meta"), g.Text(readableKind(page.Kind))),
				h.H2(h.A(h.Href(v.pageLink(page.Slug, "")), g.Text(page.Title))),
				g.If(page.Summary != "", h.P(g.Text(page.Summary))),
				g.If(page.Snippet != "" && page.Snippet != page.Summary, h.P(h.Class("view-muted"), g.Text(page.Snippet))),
			)
		})),
		next,
	)
}

func (v *viewer) page(w http.ResponseWriter, r *http.Request) {
	revision, err := queryNumber(r, "revision")
	if err != nil {
		v.problem(w, r, err)
		return
	}
	section := r.URL.Query().Get("section")
	page, err := v.service.Read(r.Context(), v.wiki.Slug, wiki.ReadRequest{
		Page: r.PathValue("slug"), Revision: revision, Section: section, Full: true,
	})
	if err != nil {
		v.problem(w, r, err)
		return
	}
	body := page.Body
	if strings.TrimSpace(section) != "" {
		// Section reads omit the rest of the body. Check the page identity
		// in case the slug changed hands between the two reads.
		full, err := v.service.Read(r.Context(), v.wiki.Slug, wiki.ReadRequest{
			Page: page.Slug, Revision: page.Revision, Full: true,
		})
		if err != nil {
			v.problem(w, r, err)
			return
		}
		if full.PageID != page.PageID {
			http.Error(w, "The page moved while loading. Reload to try again.", http.StatusConflict)
			return
		}
		body = full.Body
	}
	v.render(w, http.StatusOK, page.Title, "browse",
		h.Nav(h.Class("view-actions"), h.Aria("label", "Page"),
			h.A(h.Href(v.base+"/browse"), g.Text("All pages")),
			h.A(h.Href(v.link("/history/"+page.Slug, nil)), g.Text("History")),
			g.If(section != "", h.A(h.Href(v.revisionLink(page.Slug, page.Revision)), g.Text("Full revision"))),
			g.If(page.Revision < page.CurrentRevision, h.A(h.Href(v.pageLink(page.Slug, "")), g.Text("Latest revision"))),
			wikiui.CopyButton("Copy Markdown", body),
		),
		wikiui.Page(page, v.links()),
	)
}

func (v *viewer) history(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	page, err := v.service.Read(r.Context(), v.wiki.Slug, wiki.ReadRequest{Page: slug})
	if err != nil {
		v.problem(w, r, err)
		return
	}
	history, err := v.service.History(r.Context(), v.wiki.Slug, page.Slug,
		wiki.ListRequest{Limit: viewerPageSize, Cursor: r.URL.Query().Get("cursor")})
	if err != nil {
		v.problem(w, r, err)
		return
	}
	var next g.Node
	if history.NextCursor != "" {
		next = h.A(h.Class("view-button"), h.Href(v.link("/history/"+page.Slug, url.Values{"cursor": {history.NextCursor}})), g.Text("Older revisions"))
	}
	v.render(w, http.StatusOK, "History", "browse",
		h.Div(h.Class("view-actions"), h.A(h.Href(v.pageLink(page.Slug, "")), g.Text(page.Title))),
		h.H1(h.Class("view-title"), g.Text("Revision history")),
		h.Ul(h.Class("view-results"), g.Map(history.Items, func(revision wiki.RevisionInfo) g.Node {
			return h.Li(h.Class("view-card"),
				h.P(h.Class("view-meta"), g.Textf("Revision %d", revision.Number)),
				h.H2(g.Text(revision.Reason)), byline(revision.Actor, revision.Agent, revision.CreatedAt),
				h.Div(h.Class("view-actions"),
					h.A(h.Href(v.revisionLink(page.Slug, revision.Number)), g.Text("Read revision")),
					h.A(h.Href(v.diffLink(page.Slug, revision.Number)), g.Text("View diff")),
				),
			)
		})), next,
	)
}

func (v *viewer) diff(w http.ResponseWriter, r *http.Request) {
	from, err := queryNumber(r, "from")
	if err != nil {
		v.problem(w, r, err)
		return
	}
	to, err := queryNumber(r, "to")
	if err != nil {
		v.problem(w, r, err)
		return
	}
	diff, err := v.service.Diff(r.Context(), v.wiki.Slug, r.PathValue("slug"), from, to)
	if err != nil {
		v.problem(w, r, err)
		return
	}
	v.render(w, http.StatusOK, "Revision diff", "",
		h.Nav(h.Class("view-actions"), h.Aria("label", "Revision diff"),
			h.A(h.Href(v.pageLink(diff.Page, "")), g.Text("Current page")),
			h.A(h.Href(v.link("/history/"+diff.Page, nil)), g.Text("History")),
			h.A(h.Href(v.revisionLink(diff.Page, diff.To)), g.Text("Read this revision")),
		),
		h.H1(h.Class("view-title"), g.Text(diff.Page)),
		wikiui.RevisionDiff(diff),
	)
}

func (v *viewer) activity(w http.ResponseWriter, r *http.Request) {
	after, err := queryNumber(r, "after")
	if err != nil {
		v.problem(w, r, err)
		return
	}
	feed, err := v.service.Changes(r.Context(), v.wiki.Slug, int64(after), viewerPageSize)
	if err != nil {
		v.problem(w, r, err)
		return
	}
	var next g.Node
	if len(feed.Changes) == viewerPageSize {
		next = h.A(h.Class("view-button"), h.Href(v.link("/activity", url.Values{"after": {strconv.FormatInt(feed.Next, 10)}})), g.Text("Later changes"))
	}
	v.render(w, http.StatusOK, "Activity", "activity",
		h.H1(h.Class("view-title"), g.Text("Activity")),
		g.If(after > 0, h.P(h.Class("view-actions"), h.A(h.Href(v.base+"/activity"), g.Text("First changes")))),
		g.If(len(feed.Changes) == 0, h.P(h.Class("view-card"), g.Text("No changes to show."))),
		h.Ol(h.Class("view-activity"), g.Map(feed.Changes, v.changeCard)), next,
	)
}

func (v *viewer) changeCard(change wiki.ChangeRecord) g.Node {
	summary := []string{}
	if n := len(change.Pages); n > 0 {
		summary = append(summary, quantity(n, "page", "pages"))
	}
	if n := len(change.Sources); n > 0 {
		summary = append(summary, quantity(n, "source", "sources"))
	}
	if n := len(change.Passages); n > 0 {
		summary = append(summary, quantity(n, "passage", "passages"))
	}
	if n := len(change.PassageURIs); n > 0 {
		summary = append(summary, quantity(n, "passage link changed", "passage links changed"))
	}
	if n := len(change.RelationsAdded); n > 0 {
		summary = append(summary, quantity(n, "relation added", "relations added"))
	}
	if n := len(change.RelationsEnded); n > 0 {
		summary = append(summary, quantity(n, "relation ended", "relations ended"))
	}
	return h.Li(h.Class("view-card view-change"),
		h.P(h.Class("view-meta"), g.Textf("Change %d", change.Seq)),
		h.H2(g.Text(change.Reason)),
		byline(change.Actor, change.Agent, change.CreatedAt),
		g.If(len(summary) > 0, h.P(h.Class("view-counts"), g.Text(strings.Join(summary, " · ")))),
		g.If(len(change.Pages) > 0, h.Details(
			g.If(len(change.Pages) <= 4, g.Attr("open")),
			h.Summary(g.Text("Pages in this change")),
			h.Ul(h.Class("view-change-pages"), g.Map(change.Pages, func(page wiki.PageResult) g.Node {
				return h.Li(
					h.A(h.Href(v.revisionLink(page.Slug, page.Revision)), g.Text(page.Slug)),
					h.A(h.Href(v.diffLink(page.Slug, page.Revision)), g.Textf("Revision %d diff", page.Revision)),
				)
			})),
		)),
		g.If(len(change.Sources)+len(change.Passages) > 0, h.Details(
			h.Summary(g.Text("Sources in this change")),
			h.Ul(h.Class("view-source-list"), g.Map(slices.Concat(change.Sources, change.Passages), func(key string) g.Node {
				return h.Li(h.A(h.Href(v.sourceLink(key, "")), g.Text(key)))
			})),
		)),
		g.If(len(change.PassageURIs) > 0, h.Details(g.Attr("open"),
			h.Summary(g.Text("Passage links changed")),
			h.Ul(h.Class("view-change-pages"), g.Map(change.PassageURIs, func(link wiki.PassageURIChange) g.Node {
				from, to := link.From, link.To
				if from == "" {
					from = "no link"
				}
				if to == "" {
					to = "no link"
				}
				return h.Li(h.A(h.Href(v.sourceLink(link.Passage, "")), g.Text(link.Passage)), h.Span(g.Textf("%s → %s", from, to)))
			})),
		)),
		g.If(len(change.Warnings) > 0, h.Details(
			h.Summary(g.Text(quantity(len(change.Warnings), "warning", "warnings"))),
			h.Ul(g.Map(change.Warnings, func(warning wiki.Warning) g.Node { return h.Li(g.Text(warning.Message)) })),
		)),
	)
}

func quantity(n int, singular, plural string) string {
	if n == 1 {
		return fmt.Sprintf("1 %s", singular)
	}
	return fmt.Sprintf("%d %s", n, plural)
}

func byline(actor, agent string, at time.Time) g.Node {
	person := actor
	if agent != "" && agent != actor {
		person += " via " + agent
	}
	return h.P(h.Class("view-byline"), g.Text(person+" · "),
		h.Time(h.DateTime(at.Format(time.RFC3339)), g.Text(at.Local().Format("Jan 2, 2006 · 15:04 MST"))))
}

// externalURL returns a source's URI when it is a web address a reader can be
// sent to. Anything else is shown as text, never as a link.
func externalURL(raw string) (string, bool) {
	uri, err := url.Parse(raw)
	if err != nil || uri.Host == "" || (uri.Scheme != "http" && uri.Scheme != "https") {
		return "", false
	}
	return uri.String(), true
}

// source shows the evidence behind a citation. When a citation has a passage
// URL, opening the citation goes directly there. The source details remain
// available for inspecting the evidence and for citations with only a locator.
func (v *viewer) source(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	key, locator := query.Get("key"), query.Get("locator")
	cited, err := v.service.Source(r.Context(), v.wiki.Slug, key, locator)
	if err != nil {
		v.problem(w, r, err)
		return
	}
	button := func(label, href string, primary bool) g.Node {
		class := "view-button"
		if !primary {
			class += " view-button-quiet"
		}
		return h.A(h.Class(class), h.Href(href), g.Text(label))
	}
	documentURL, hasDocument := externalURL(cited.URI)
	var resolved g.Node
	if cited.Passage != nil && cited.Passage.Text != "" {
		resolved = g.Group{h.BlockQuote(g.Text(cited.Passage.Text)), wikiui.CopyButton("Copy quote", cited.Passage.Text)}
	}

	if passage := cited.Registered; passage != nil {
		passageURL, hasPassage := externalURL(passage.URI)
		if hasPassage && query.Get("open") == "passage" {
			http.Redirect(w, r, passageURL, http.StatusFound)
			return
		}
		var actions g.Group
		if hasPassage {
			actions = append(actions, button("Open passage", passageURL, true))
		}
		if hasDocument {
			actions = append(actions, button("Open document", documentURL, !hasPassage))
		}
		v.render(w, http.StatusOK, cited.Title, "", h.Section(h.Class("view-card view-source"),
			h.P(h.Class("view-meta"), g.Text(passage.Key), wikiui.CopyButton("Copy key", passage.Key)),
			h.H1(h.Class("view-title"), g.Text(cited.Title)),
			h.P(g.Text("Passage of "), h.A(h.Href(v.sourceLink(cited.Key, "")), g.Text(cited.Key))),
			h.P(g.Textf("Locator: %s", passage.Locator)),
			g.If(locator != "" && locator != passage.Locator, h.P(g.Textf("Cited at: %s", locator))),
			g.If(passage.Quote != "", h.BlockQuote(h.Class("view-quote"),
				g.If(passage.Prefix != "", h.Span(h.Class("view-muted"), g.Text(passage.Prefix))),
				h.Mark(g.Text(passage.Quote)),
				g.If(passage.Suffix != "", h.Span(h.Class("view-muted"), g.Text(passage.Suffix))),
			)),
			g.If(passage.Quote != "", wikiui.CopyButton("Copy quote", passage.Quote)),
			g.If(passage.ExternalRef != "", h.P(h.Class("view-muted"), g.Textf("Reference: %s", passage.ExternalRef),
				wikiui.CopyButton("Copy reference", passage.ExternalRef))),
			g.If(passage.Version != "", h.P(h.Class("view-muted"), g.Textf("Text version: %s", passage.Version))),
			g.If(cited.Version != "", h.P(h.Class("view-muted"), g.Textf("Document version: %s", cited.Version))),
			g.If(!hasPassage && hasDocument, h.P(h.Class("view-muted"), g.Text("This passage has no link of its own. Open the document and go to the locator."))),
			g.If(len(actions) > 0, h.P(h.Class("view-source-actions"), actions)),
			resolved,
		))
		return
	}

	passages, err := v.service.Passages(r.Context(), v.wiki.Slug, cited.Key,
		wiki.ListRequest{Limit: viewerPageSize, Cursor: query.Get("cursor")})
	if err != nil {
		v.problem(w, r, err)
		return
	}
	var registered g.Node
	if len(passages.Items) > 0 {
		var next g.Node
		if passages.NextCursor != "" {
			next = h.P(h.A(h.Href(v.link("/source", url.Values{"key": {cited.Key}, "cursor": {passages.NextCursor}})), g.Text("More passages")))
		}
		registered = h.Section(h.Class("view-passages"), h.H2(g.Text("Passages")),
			h.Ul(g.Map(passages.Items, func(passage wiki.PassageRecord) g.Node {
				return h.Li(h.A(h.Href(v.citationLink(passage.Key, "")), g.Text(passage.Locator)),
					h.Span(h.Class("view-muted"), g.Text(" · "+passage.Key)), wikiui.CopyButton("Copy key", passage.Key))
			})), next)
	}
	var external g.Node
	if hasDocument {
		external = h.P(h.Class("view-source-actions"), button("Open source", documentURL, true))
	}
	v.render(w, http.StatusOK, cited.Title, "", h.Section(h.Class("view-card view-source"),
		h.P(h.Class("view-meta"), g.Text(cited.Key), wikiui.CopyButton("Copy key", cited.Key)),
		h.H1(h.Class("view-title"), g.Text(cited.Title)),
		g.If(locator != "", h.P(g.Textf("Locator: %s", locator))),
		g.If(cited.Version != "", h.P(g.Textf("Version: %s", cited.Version))),
		external, resolved, registered,
	))
}
