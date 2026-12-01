package wiki

import "strings"

const (
	// How much of the body diffs one preview carries: so many lines for each
	// page, and so many for the whole change.
	previewPageLines = 100
	previewLines     = 300
	previewContext   = 2
)

// Preview shows the page content and fields that would change in a dry run,
// along with the relations that would be added or ended.
type Preview struct {
	// Pages are the pages whose content would change, in the order the change
	// names them.
	Pages []PagePreview `json:"pages,omitempty"`
	// RelationsAdded are the new relations. They have no ID yet.
	RelationsAdded []RelationView `json:"relations_added,omitempty"`
	// RelationsEnded are the relations that would stop being current, shown as
	// the change would leave them.
	RelationsEnded []RelationView `json:"relations_ended,omitempty"`
}

// PagePreview is what a change would do to one page's content. A new page is
// compared with an empty one.
type PagePreview struct {
	Page string `json:"page"`
	// Changed, Fields and BodyDiff read as they do in a RevisionDiff.
	Changed  []string      `json:"changed"`
	Fields   []FieldChange `json:"fields,omitempty"`
	BodyDiff string        `json:"body_diff,omitempty"`
	// BodyDiffTruncated means lines or parts of lines were left out.
	BodyDiffTruncated bool `json:"body_diff_truncated,omitempty"`
}

// preview describes the finished plan for a reviewer.
func (p *plan) preview() (*Preview, error) {
	preview := &Preview{}
	left := previewLines
	for _, d := range p.pages {
		if d.content == nil {
			continue
		}
		page := PagePreview{Page: d.slug}
		page.Changed, page.Fields = compare(d.before, *d.content)
		if d.before.Body != d.content.Body {
			if left > 0 {
				page.BodyDiff, page.BodyDiffTruncated = diffLines(d.before.Body, d.content.Body, previewContext, min(previewPageLines, left))
				left -= strings.Count(page.BodyDiff, "\n") - strings.Count(page.BodyDiff, "@@\n")
			} else {
				page.BodyDiffTruncated = true
			}
		}
		preview.Pages = append(preview.Pages, page)
	}

	var added, ended []Relation
	for _, addition := range p.additions {
		relation := addition.relation
		relation.ID = RelationID{}
		added = append(added, relation)
	}
	for _, ending := range p.endings {
		relation := p.ended[ending.Relation]
		if ending.ValidTo != "" {
			relation.ValidTo = ending.ValidTo
		}
		relation.End = &RelationEnd{Reason: ending.Reason}
		ended = append(ended, relation)
	}
	var err error
	if preview.RelationsAdded, err = p.view(added); err != nil {
		return nil, err
	}
	if preview.RelationsEnded, err = p.view(ended); err != nil {
		return nil, err
	}
	return preview, nil
}

// view names the pages of relations as the change would leave them: a page it
// creates, moves, retitles or archives is shown that way.
func (p *plan) view(relations []Relation) ([]RelationView, error) {
	views, err := viewRelations(p.ctx, p.store, relations, PageID{})
	if err != nil {
		return nil, err
	}
	redraw := func(ref *PageRef, id PageID) {
		d := p.byID[id]
		if d == nil {
			return
		}
		ref.Slug, ref.Kind, ref.Archived = d.slug, d.kind, d.archived
		if d.content != nil {
			ref.Title = d.content.Title
		}
	}
	for i, relation := range relations {
		redraw(&views[i].From, relation.From)
		redraw(&views[i].To, relation.To)
	}
	return views, nil
}
