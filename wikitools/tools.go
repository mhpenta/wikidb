package wikitools

import (
	"context"
	"strings"

	"github.com/mhpenta/wikidb/guide"
	"github.com/mhpenta/wikidb/tools"
	"github.com/mhpenta/wikidb/wiki"
)

// wiki_overview

type overviewInput struct {
	scope
	Topic string `json:"topic,omitempty" jsonschema:"A guide topic to read in full, by the name this tool lists it under. Omit for the overview."`
}

type overviewOutput struct {
	Wiki        *wiki.Wiki `json:"wiki,omitempty"`
	Conventions string     `json:"conventions,omitempty"`
	// Syntax is the short form of what a page body can hold.
	Syntax        string              `json:"syntax,omitempty"`
	Guide         []guide.Topic       `json:"guide,omitempty"`
	PageKinds     []wiki.PageKind     `json:"page_kinds,omitempty"`
	RelationTypes []wiki.RelationType `json:"relation_types,omitempty"`
	Stats         *wiki.Stats         `json:"stats,omitempty"`
	// Home is the wiki's home page, or the slug where one would go.
	Home *wiki.HomePage `json:"home,omitempty"`
	// Limits says how large a page can be, and past what size wiki_read
	// returns an outline in place of the whole body.
	Limits *wiki.Limits `json:"limits,omitempty"`

	// Topic and Content are set when one guide topic was asked for.
	Topic   string `json:"topic,omitempty"`
	Content string `json:"content,omitempty"`
}

func (b builder) overview() tools.Tool {
	return tools.NewTool("wiki_overview",
		"Start here. Returns what you need to use this wiki: its home page, which says what the wiki covers and links to its main pages, its page kinds and relation types, the conventions to follow, the link and citation syntax, the guide topics, and counts of pages and of open problems. Pass topic to read one guide topic in full."+untrusted,
		overrides,
		func(ctx context.Context, input overviewInput) (overviewOutput, error) {
			name, err := b.in(input.scope)
			if err != nil {
				return overviewOutput{}, err
			}
			if topic := strings.TrimSpace(input.Topic); topic != "" {
				// Reading the guide needs the same permission as reading the wiki.
				if err := b.service.Authorize(ctx, name, wiki.PermissionRead); err != nil {
					return overviewOutput{}, err
				}
				content, found := guide.Content(topic)
				if !found || !b.offers(topic) {
					names := []string{}
					for _, listed := range guide.Topics(b.writes) {
						names = append(names, listed.Name)
					}
					return overviewOutput{}, &wiki.Error{
						Code:    wiki.CodeNotFound,
						Message: "the guide has no topic " + topic + ". Its topics are: " + strings.Join(names, ", "),
						Details: map[string]any{"topics": names},
					}
				}
				return overviewOutput{Topic: strings.ToLower(topic), Content: content}, nil
			}
			overview, err := b.service.Overview(ctx, name)
			if err != nil {
				return overviewOutput{}, err
			}
			return overviewOutput{
				Wiki: &overview.Wiki, Conventions: overview.Conventions, Syntax: guide.Syntax, Guide: guide.Topics(b.writes),
				PageKinds: overview.PageKinds, RelationTypes: overview.RelationTypes, Stats: &overview.Stats, Home: &overview.Home, Limits: &overview.Limits,
			}, nil
		},
		readOnly("Wiki overview", "Reading the wiki overview")...)
}

// offers reports whether a guide topic is one this set of tools lists.
func (b builder) offers(topic string) bool {
	for _, listed := range guide.Topics(b.writes) {
		if listed.Name == strings.ToLower(topic) {
			return true
		}
	}
	return false
}

// wiki_find

type findInput struct {
	scope
	Query           string `json:"query,omitempty" jsonschema:"Full-text search of titles, aliases, summaries, bodies and tags."`
	Name            string `json:"name,omitempty" jsonschema:"Finds the pages a name stands for: as a slug, as a slug that now redirects, or as a title or an alias. Case and punctuation are ignored. Archived pages are found too."`
	ExternalID      string `json:"external_id,omitempty" jsonschema:"Finds the page tied to a record in another system, written scheme:value, such as cik:0000320193."`
	Problem         string `json:"problem,omitempty" jsonschema:"Lists something to fix: wanted (links to pages that do not exist), orphans (pages nothing leads to) or uncited_relations."`
	Kind            string `json:"kind,omitempty" jsonschema:"Narrows a search or a list to one page kind."`
	Tag             string `json:"tag,omitempty" jsonschema:"Narrows a search or a list to pages with this tag."`
	Prefix          string `json:"prefix,omitempty" jsonschema:"Narrows a search or a list to slugs that start with this, such as companies/."`
	IncludeArchived bool   `json:"include_archived,omitempty" jsonschema:"Also return archived pages in a search or a list."`
	page
}

type findOutput struct {
	// Count is how many results this call returned, so that none is plain to see.
	Count      int                 `json:"count"`
	Pages      []wiki.FoundPage    `json:"pages,omitempty"`
	Wanted     []wiki.WantedPage   `json:"wanted,omitempty"`
	Relations  []wiki.RelationView `json:"relations,omitempty"`
	NextCursor string              `json:"next_cursor,omitempty"`
}

func (b builder) find() tools.Tool {
	return tools.NewTool("wiki_find",
		"Find pages. Give one of query, name, external_id and problem. With none of them it lists pages in slug order, and kind, tag and prefix narrow a list or a search. Call it with name before you create a page, so that one subject does not get two pages. Results are short: slug, kind, title, summary and revision. Use wiki_read for the page itself."+untrusted,
		overrides,
		func(ctx context.Context, input findInput) (findOutput, error) {
			name, err := b.in(input.scope)
			if err != nil {
				return findOutput{}, err
			}
			request := wiki.FindRequest{
				Query: input.Query, Name: input.Name, Problem: input.Problem,
				PageFilter:  wiki.PageFilter{Kind: input.Kind, Tag: input.Tag, Prefix: input.Prefix, IncludeArchived: input.IncludeArchived},
				ListRequest: input.request(),
			}
			if external := strings.TrimSpace(input.ExternalID); external != "" {
				scheme, value, found := strings.Cut(external, ":")
				if !found || scheme == "" || value == "" {
					return findOutput{}, invalid("external_id is written scheme:value, such as cik:0000320193")
				}
				request.ExternalID = wiki.ExternalID{Scheme: scheme, Value: value}
			}
			found, err := b.service.Find(ctx, name, request)
			if err != nil {
				return findOutput{}, err
			}
			return findOutput{
				Count: len(found.Pages) + len(found.Wanted) + len(found.Relations),
				Pages: found.Pages, Wanted: found.Wanted, Relations: found.Relations, NextCursor: found.NextCursor,
			}, nil
		},
		readOnly("Find pages", "Searching the wiki")...)
}

// wiki_read

type readInput struct {
	scope
	Page         string  `json:"page,omitempty" jsonschema:"The slug of the page. An old slug works, and the result says where it led."`
	Revision     *int    `json:"revision,omitempty" jsonschema:"Page content only. Omit for the current revision. For relations on a date, use as_of."`
	Section      *string `json:"section,omitempty" jsonschema:"Page content only. Return the section under this heading."`
	Full         *bool   `json:"full,omitempty" jsonschema:"Page content only. Return the whole body even when it would usually come back as an outline."`
	List         string  `json:"list,omitempty" jsonschema:"relations or backlinks. Lists them for the page, some at a time, in place of the page itself. Use it when a page has more than it shows, or to see relations that have ended. With source in place of page: passages, which lists the passages registered in that source."`
	RelationType *string `json:"relation_type,omitempty" jsonschema:"With list set to relations, only relations of this type."`
	IncludeEnded *bool   `json:"include_ended,omitempty" jsonschema:"With list set to relations, also the relations that were ended or retracted. Each says which."`
	AsOf         *string `json:"as_of,omitempty" jsonschema:"With list set to relations, a day written YYYY-MM-DD. Lists the relations that held on that day: ones since ended are included, retracted ones are not. Not with include_ended."`
	Source       string  `json:"source,omitempty" jsonschema:"The key of a source, or of a passage registered in one. Returns the registered source in place of a page. For a passage key it is the source the passage is part of, with the passage under registered_passage: its locator, and the uri that opens it when it has one."`
	Locator      *string `json:"locator,omitempty" jsonschema:"With a source lookup, where in it, such as p. 34. The cited passage is returned when the host can resolve it."`
	page
}

// validate checks that every option belongs to the selected read mode.
func (in readInput) validate(list string) error {
	hasSource := strings.TrimSpace(in.Source) != ""
	switch {
	case list != "" && list != "relations" && list != "backlinks" && list != "passages":
		return invalid("list must be relations, backlinks or passages")
	case hasSource && (strings.TrimSpace(in.Page) != "" || (list != "" && list != "passages")):
		return invalid("give source on its own for a lookup, or with list set to passages")
	case list == "passages" && !hasSource:
		return invalid("to list passages, give the source key")
	case list == "relations" && in.Revision != nil:
		return invalid("revision selects page content. To list relations that held on a date, use as_of")
	case (hasSource || list != "") && (in.Revision != nil || in.Section != nil || in.Full != nil):
		return invalid("revision, section and full apply only when reading page content")
	case valueOrZero(in.Full) && strings.TrimSpace(valueOrZero(in.Section)) != "":
		return invalid("choose section to read one section or full to read the entire page")
	case list != "relations" && (in.AsOf != nil || in.IncludeEnded != nil || in.RelationType != nil):
		return invalid("set list to relations to use as_of, include_ended or relation_type")
	case in.Locator != nil && (!hasSource || list != ""):
		return invalid("locator applies to a source lookup. Give source and locator together")
	case list == "" && in.page != (page{}):
		return invalid("limit and cursor apply only when listing relations, backlinks or passages")
	}
	return nil
}

type readOutput struct {
	Page      *wiki.PageView      `json:"page,omitempty"`
	Relations []wiki.RelationView `json:"relations,omitempty"`
	Backlinks []wiki.PageSummary  `json:"backlinks,omitempty"`
	Source    *wiki.CitedSource   `json:"source,omitempty"`
	// Passages are the passages registered in the source that was asked for.
	Passages []wiki.PassageRecord `json:"passages,omitempty"`
	// Count is set for a list, so that an empty one is plain to see.
	Count      *int   `json:"count,omitempty"`
	NextCursor string `json:"next_cursor,omitempty"`
}

func (b builder) read() tools.Tool {
	return tools.NewTool("wiki_read",
		"Read one page: its content, the revision number an edit must be based on, its current relations in both directions, the pages that link to it, and the sources cited in the body text returned. A long page comes back as an outline with the size of each section: read the sections you need, or set full. If sources_truncated is true, read a smaller section or look up a source by key. A relation is current until the wiki ends it, whatever its valid_to says, so read the dates. A cited passage is listed under passages with the uri that opens it, and its source under sources. Two other modes: list pages through a page's relations or backlinks, and with as_of lists the relations that held on a given day; source returns a registered source or passage by key, and with list set to passages, the passages registered in a source."+untrusted,
		overrides,
		func(ctx context.Context, input readInput) (readOutput, error) {
			name, err := b.in(input.scope)
			if err != nil {
				return readOutput{}, err
			}
			list := strings.ToLower(strings.TrimSpace(input.List))
			if err := input.validate(list); err != nil {
				return readOutput{}, err
			}
			switch {
			case list == "passages":
				listed, err := b.service.Passages(ctx, name, input.Source, input.request())
				if err != nil {
					return readOutput{}, err
				}
				count := len(listed.Items)
				return readOutput{Passages: listed.Items, Count: &count, NextCursor: listed.NextCursor}, nil

			case strings.TrimSpace(input.Source) != "":
				source, err := b.service.Source(ctx, name, input.Source, valueOrZero(input.Locator))
				if err != nil {
					return readOutput{}, err
				}
				return readOutput{Source: &source}, nil

			case list == "relations":
				listed, err := b.service.Relations(ctx, name, wiki.RelationsRequest{
					Page: input.Page, Type: valueOrZero(input.RelationType), IncludeEnded: valueOrZero(input.IncludeEnded),
					AsOf: wiki.Date(valueOrZero(input.AsOf)), ListRequest: input.request(),
				})
				if err != nil {
					return readOutput{}, err
				}
				count := len(listed.Items)
				return readOutput{Relations: listed.Items, Count: &count, NextCursor: listed.NextCursor}, nil

			case list == "backlinks":
				listed, err := b.service.Backlinks(ctx, name, input.Page, input.request())
				if err != nil {
					return readOutput{}, err
				}
				count := len(listed.Items)
				return readOutput{Backlinks: listed.Items, Count: &count, NextCursor: listed.NextCursor}, nil

			}
			view, err := b.service.Read(ctx, name, wiki.ReadRequest{
				Page: input.Page, Revision: valueOrZero(input.Revision), Section: valueOrZero(input.Section), Full: valueOrZero(input.Full),
			})
			if err != nil {
				return readOutput{}, err
			}
			return readOutput{Page: &view}, nil
		},
		readOnly("Read a page", "Reading a wiki page")...)
}

// wiki_history

type historyInput struct {
	scope
	Page  string `json:"page,omitempty" jsonschema:"The slug of a page. Omit it to read the wiki's change feed."`
	Diff  *bool  `json:"diff,omitempty" jsonschema:"With page, show what changed in place of the list of revisions. With no from or to, it shows the latest change."`
	From  *int   `json:"from,omitempty" jsonschema:"With page, the revision number to compare from. Defaults to the one before to."`
	To    *int   `json:"to,omitempty" jsonschema:"With page, the revision number to compare to. Defaults to the current one."`
	After *int64 `json:"after,omitempty" jsonschema:"Without page, return the changes after this sequence number. Start from 0, then pass the next that each result returns."`
	page
}

type historyOutput struct {
	Revisions  []wiki.RevisionInfo `json:"revisions,omitempty"`
	NextCursor string              `json:"next_cursor,omitempty"`
	Diff       *wiki.RevisionDiff  `json:"diff,omitempty"`
	Changes    []wiki.ChangeRecord `json:"changes,omitempty"`
	// Next is set for the change feed: pass it as after to read on.
	Next *int64 `json:"next,omitempty"`
}

func (b builder) history() tools.Tool {
	return tools.NewTool("wiki_history",
		"List a page's revisions, newest first, with who made each change and why. Pass next_cursor back as cursor for more revisions. With page and diff, from, or to, compare two revisions in a single result. Omit page to read the wiki-wide change feed, oldest first. Pass the feed's next sequence number back as after."+untrusted,
		overrides,
		func(ctx context.Context, input historyInput) (historyOutput, error) {
			name, err := b.in(input.scope)
			if err != nil {
				return historyOutput{}, err
			}
			if strings.TrimSpace(input.Page) == "" {
				if input.Diff != nil || input.From != nil || input.To != nil {
					return historyOutput{}, invalid("diff, from and to compare revisions of one page. Give the page")
				}
				if input.Cursor != nil {
					return historyOutput{}, invalid("to continue the change feed, pass its next sequence number as after. cursor is for a page's revision history")
				}
				feed, err := b.service.Changes(ctx, name, valueOrZero(input.After), valueOrZero(input.Limit))
				if err != nil {
					return historyOutput{}, err
				}
				return historyOutput{Changes: feed.Changes, Next: &feed.Next}, nil
			}
			if input.After != nil {
				return historyOutput{}, invalid("after reads the wiki's change feed. Leave page out to use it")
			}
			if valueOrZero(input.Diff) || input.From != nil || input.To != nil {
				if input.page != (page{}) {
					return historyOutput{}, invalid("a diff compares two revisions in one result. Omit limit and cursor")
				}
				diff, err := b.service.Diff(ctx, name, input.Page, valueOrZero(input.From), valueOrZero(input.To))
				if err != nil {
					return historyOutput{}, err
				}
				return historyOutput{Diff: &diff}, nil
			}
			listed, err := b.service.History(ctx, name, input.Page, input.request())
			if err != nil {
				return historyOutput{}, err
			}
			return historyOutput{Revisions: listed.Items, NextCursor: listed.NextCursor}, nil
		},
		readOnly("Wiki history", "Reading wiki history")...)
}

// wiki_edit_page

type editPageInput struct {
	scope
	ExpectedPageID   wiki.PageID `json:"expected_page_id,omitzero" jsonschema:"Send the page_id from wiki_read with each edit. Required when requires_page_id is true."`
	Page             string      `json:"page" jsonschema:"The slug of the page."`
	ExpectedRevision int         `json:"expected_revision" jsonschema:"The revision number the edits are based on, as wiki_read returned it."`
	Edits            []wiki.Edit `json:"edits" jsonschema:"Applied in order, as one new revision. Each edit sets exactly one field."`
	Reason           string      `json:"reason" jsonschema:"Why the page is edited. It is shown in the page history."`
	IdempotencyKey   string      `json:"idempotency_key,omitempty" jsonschema:"Repeat the same key and edit to replay the first committed result without writing again."`
	DryRun           bool        `json:"dry_run,omitempty" jsonschema:"Check the edit and return what it would do, with a diff of the page under preview, without writing anything."`
}

func (b builder) editPage() tools.Tool {
	return tools.NewTool("wiki_edit_page",
		"Edit one existing page. Give the page, the page_id and revision number wiki_read returned, a reason, and the edits: append, replace_text, replace_section, or one of the set_ edits. They apply in order and make one new revision. Give an idempotency_key if you may need to retry the same request. If the page has changed since you read it, the call fails with a conflict that shows what changed, so you can make the edit again on the current revision. To create a page, or to change several things at once, use wiki_change.",
		overrides,
		func(ctx context.Context, input editPageInput) (wiki.ChangeResult, error) {
			name, err := b.in(input.scope)
			if err != nil {
				return wiki.ChangeResult{}, err
			}
			return b.service.Apply(ctx, name, wiki.Change{
				Reason: input.Reason, IdempotencyKey: input.IdempotencyKey, DryRun: input.DryRun,
				Operations: []wiki.Operation{{EditPage: &wiki.EditPage{Page: input.Page, ExpectedPageID: input.ExpectedPageID, ExpectedRevision: input.ExpectedRevision, Edits: input.Edits}}},
			})
		},
		writing("Edit a page", "Editing a wiki page", false, tools.RiskLevelLow)...)
}

// wiki_change

type changeInput struct {
	scope
	wiki.Change
}

func (b builder) change() tools.Tool {
	return tools.NewTool("wiki_change",
		"Make any set of changes as one atomic change: create, edit, move, archive and unarchive pages, add and end relations, register sources and the passages in them, and repair a passage's link. Operations run in order, and either all apply or none do. A later operation can use a page, a source or a passage an earlier one created, so put_source comes before put_passage, and both before the operation that cites them. A list of one operation is normal. The result lists each page touched with its new revision number, and warnings that did not stop the change. Set dry_run to check a change first: nothing is written, and the result's preview shows a diff of each page and the relations that would be added and ended.",
		overrides,
		func(ctx context.Context, input changeInput) (wiki.ChangeResult, error) {
			name, err := b.in(input.scope)
			if err != nil {
				return wiki.ChangeResult{}, err
			}
			return b.service.Apply(ctx, name, input.Change)
		},
		writing("Change the wiki", "Changing the wiki", false, tools.RiskLevelLow)...)
}

// wiki_define

type defineInput struct {
	scope
	PageKinds     []wiki.PageKind     `json:"page_kinds,omitempty" jsonschema:"Page kinds to add, or to replace by name."`
	RelationTypes []wiki.RelationType `json:"relation_types,omitempty" jsonschema:"Relation types to add, or to replace by name."`
}

type defineOutput struct {
	PageKinds     []string `json:"page_kinds,omitempty"`
	RelationTypes []string `json:"relation_types,omitempty"`
}

func (b builder) define() tools.Tool {
	return tools.NewTool("wiki_define",
		"Add page kinds and relation types to a wiki, or replace the ones with the same names. Page kinds are applied first, so a relation type can name a kind defined in the same call. Each definition is applied on its own: if one is refused, the ones before it stay. Existing pages are not changed, and a page whose properties no longer fit a new schema is reported the next time it is edited.",
		overrides,
		func(ctx context.Context, input defineInput) (defineOutput, error) {
			name, err := b.in(input.scope)
			if err != nil {
				return defineOutput{}, err
			}
			if len(input.PageKinds)+len(input.RelationTypes) == 0 {
				return defineOutput{}, invalid("give at least one page kind or relation type to define")
			}
			var defined defineOutput
			for _, kind := range input.PageKinds {
				if err := b.service.DefinePageKind(ctx, name, kind); err != nil {
					return defineOutput{}, err
				}
				defined.PageKinds = append(defined.PageKinds, strings.TrimSpace(kind.Name))
			}
			for _, relationType := range input.RelationTypes {
				if err := b.service.DefineRelationType(ctx, name, relationType); err != nil {
					return defineOutput{}, err
				}
				defined.RelationTypes = append(defined.RelationTypes, strings.TrimSpace(relationType.Name))
			}
			return defined, nil
		},
		writing("Define the vocabulary", "Defining wiki vocabulary", true, tools.RiskLevelMedium)...)
}
