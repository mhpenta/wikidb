package wiki

import (
	"encoding/json"
	"time"
)

// Wiki is a space with its own pages, vocabulary and access boundary. One wiki
// usually holds many subjects and everything they share.
type Wiki struct {
	// Store counters for detecting concurrent commits and definition writes.
	LastSeq           int64 `json:"-"`
	VocabularyVersion int64 `json:"-"`

	ID        WikiID    `json:"id"`
	Slug      string    `json:"slug"`
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"created_at"`
}

// Page is a stable identity. Its content lives in revisions.
type Page struct {
	// RequiresPageID remains set after taking a different page's slug.
	RequiresPageID bool   `json:"-"`
	ID             PageID `json:"id"`
	// Slug is the page's address, such as "companies/acme". It can change. The old
	// slug then redirects here.
	Slug string `json:"slug"`
	// Kind is a page kind the wiki has registered, such as "company".
	Kind        string       `json:"kind"`
	ExternalIDs []ExternalID `json:"external_ids,omitempty"`
	// Revision is the number of the current revision.
	Revision   int        `json:"revision"`
	ArchivedAt *time.Time `json:"archived_at,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
}

// ExternalID ties a page to a record the host owns, such as {"cik", "0000320193"}.
// Each is unique within a wiki.
type ExternalID struct {
	Scheme string `json:"scheme" jsonschema:"Names the system, such as cik. It cannot hold a colon."`
	Value  string `json:"value" jsonschema:"The record in that system."`
}

func (e ExternalID) String() string { return e.Scheme + ":" + e.Value }

// Content is what a revision holds and what a new page starts with.
type Content struct {
	Title   string `json:"title" jsonschema:"The name of the subject."`
	Summary string `json:"summary,omitempty" jsonschema:"One line that says what the subject is. It is shown in lists and search results."`
	// Aliases are other names for the subject. They are searched, and checked when
	// a page is created so the same subject is not written twice.
	Aliases []string `json:"aliases,omitempty" jsonschema:"Other names for the subject, such as Acme Corp. They are searched, and checked when a page is created."`
	// Body is Markdown. [[slug]] links to a page and [@key, locator] cites a source.
	Body string `json:"body,omitempty" jsonschema:"Markdown. [[slug]] links to a page and [@key, locator] cites a registered source."`
	// Properties is a JSON object of structured facts. It is validated against the
	// page kind's schema when there is one.
	Properties json.RawMessage `json:"properties,omitempty" jsonschema:"A JSON object of structured facts, such as a ticker. It must fit the schema of the page kind, if the kind has one."`
	Tags       []string        `json:"tags,omitempty" jsonschema:"Short labels for grouping pages. They are stored in lower case."`
}

// Revision is an immutable version of a page, identified by the page and a
// number. Numbers start at 1 and have no gaps.
type Revision struct {
	Page   PageID   `json:"page"`
	Number int      `json:"number"`
	Change ChangeID `json:"change"`
	Content
	CreatedAt time.Time `json:"created_at"`
}

// RevisionInfo describes a revision in a page's history, without its content.
type RevisionInfo struct {
	Number    int       `json:"number"`
	Change    ChangeID  `json:"change"`
	Actor     string    `json:"actor"`
	Agent     string    `json:"agent,omitempty"`
	Reason    string    `json:"reason"`
	CreatedAt time.Time `json:"created_at"`
}

// PageSummary is a page in a list or a search result.
type PageSummary struct {
	Slug     string `json:"slug"`
	Kind     string `json:"kind"`
	Title    string `json:"title"`
	Summary  string `json:"summary,omitempty"`
	Revision int    `json:"revision"`
	Archived bool   `json:"archived,omitempty"`
}

// PageKind is a kind of page a wiki has registered.
type PageKind struct {
	Name        string `json:"name" jsonschema:"Lower-case letters, digits, _ and -, such as company."`
	Description string `json:"description,omitempty" jsonschema:"What pages of this kind are about. Agents read it to choose a kind."`
	// PropertiesSchema is an optional JSON Schema for the properties of pages of
	// this kind.
	PropertiesSchema json.RawMessage `json:"properties_schema,omitempty" jsonschema:"Optional JSON Schema (draft 2020-12) for the properties of pages of this kind. It cannot refer outside itself."`
}
