package wiki

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// Source is a document or record that pages and relations cite. Its key is its
// identity within a wiki, such as "acme-10k-2025". A part of a source that a
// claim rests on can be registered too, as a PassageRecord.
//
// A key names one document for good. URI, ExternalRef and Version say which
// document that is, so each can be filled in once and never changed: citations
// were written against them, and an old revision must go on citing what its
// author read. A new version of a document is a new source with a new key.
// Title and Metadata describe the source and can be corrected at any time.
type Source struct {
	Key   string `json:"key" jsonschema:"Short and stable, such as acme-10k-2025: letters, digits and _ - . : /"`
	Title string `json:"title" jsonschema:"What a person would call the source, such as Acme 2025 Form 10-K."`
	URI   string `json:"uri,omitempty" jsonschema:"Where a person can open the source."`
	// ExternalRef identifies the source in a system the host owns. Only the host's
	// SourceResolver knows what it means.
	ExternalRef string `json:"external_ref,omitempty" jsonschema:"Identifies the source in a system the host owns."`
	// Version pins what was cited, such as a document version or a content digest.
	Version  string          `json:"version,omitempty" jsonschema:"Pins what was cited, such as a document version or a content digest."`
	Metadata json.RawMessage `json:"metadata,omitempty" jsonschema:"A JSON object of anything else worth keeping about the source."`
}

// Merge returns the record that putting given leaves, when s is the source
// already stored under its key. The title is replaced. Metadata is replaced when
// given has any. URI, ExternalRef and Version are filled in where s has none,
// and kept where given leaves them empty. Where both have a value and the
// values differ, Merge returns a source_mismatch and changes nothing.
func (s Source) Merge(given Source) (Source, error) {
	merged := s
	merged.Title = given.Title
	if len(given.Metadata) > 0 {
		merged.Metadata = given.Metadata
	}
	var fields, differences []string
	fix := func(name string, stored *string, wanted string) {
		switch {
		case wanted == "" || wanted == *stored:
		case *stored == "":
			*stored = wanted
		default:
			fields = append(fields, name)
			differences = append(differences, fmt.Sprintf("%s %q, not %q", name, *stored, wanted))
		}
	}
	fix("uri", &merged.URI, given.URI)
	fix("external_ref", &merged.ExternalRef, given.ExternalRef)
	fix("version", &merged.Version, given.Version)
	if len(fields) > 0 {
		return Source{}, &Error{
			Code: CodeSourceMismatch,
			Message: fmt.Sprintf("source %q is already registered with %s. These cannot change once set, because citations were written against them. Register the other document under a new key and cite that key",
				s.Key, strings.Join(differences, " and ")),
			Details: map[string]any{"source": s.Key, "fields": fields, "stored": s},
		}
	}
	return merged, nil
}

// PassageRecord is one registered part of a source that claims cite: a note, a
// table, a sentence. A source is a whole document, and one document can support
// many claims. Registering the passage behind a claim gives the claim a key of
// its own to cite, so a reader can open that passage, and a link that breaks is
// repaired once, in the record, for every page that cites it.
//
// A key names one piece of evidence for good, as a source's key names one
// document. Source says which document the passage is in, and Quote, Prefix,
// Suffix, ExternalRef and Version say which part of it. Each of those can be
// filled in once and never changed. Evidence that has changed, such as a
// restated figure, is a new passage with a new key.
//
// Locator and URI only help a reader find the passage. A locator can be
// corrected by putting the passage again. A URI is changed only on purpose,
// with a SetPassageURI operation.
//
// A passage's key shares one space with the keys of sources, and a citation
// can name either. A key is often spelled "document/passage", such as
// "acme-10k-2025/customer-concentration". That is a convention for readers:
// Source is what says which document a passage belongs to.
type PassageRecord struct {
	Key string `json:"key" jsonschema:"Short and stable. By convention the source's key, a slash, and a few words for the passage, such as acme-10k-2025/customer-concentration."`
	// Source is the key of the document the passage is part of.
	Source string `json:"source" jsonschema:"The key of the registered source the passage is part of. It must be a document, not another passage."`
	// Locator says where in the document, for a person: "Note 10, p. 87".
	Locator string `json:"locator" jsonschema:"Where in the source, for a person, such as Note 10, p. 87."`
	// Quote is the passage's exact words. Prefix and Suffix are the words just
	// before and after it, which tell it apart when the quote appears more than
	// once.
	Quote  string `json:"quote,omitempty" jsonschema:"The exact words of the passage. Give this, or external_ref, or both."`
	Prefix string `json:"prefix,omitempty" jsonschema:"With quote, the words just before it, when the quote appears more than once."`
	Suffix string `json:"suffix,omitempty" jsonschema:"With quote, the words just after it."`
	// ExternalRef identifies the passage in the system it came from, such as the
	// ID of a saved highlight.
	ExternalRef string `json:"external_ref,omitempty" jsonschema:"Identifies the passage in the system it came from, such as the id of a saved highlight."`
	// Version pins the text the passage was read from, such as a digest of the
	// document's text at the time the quote was checked against it.
	Version string `json:"version,omitempty" jsonschema:"Pins the text the passage was read from, such as a digest of the source text the quote was checked against."`
	// URI opens the passage itself. Without one, a reader is sent to the
	// document and shown the locator.
	URI string `json:"uri,omitempty" jsonschema:"Where a person can open the passage itself. Use a link that lasts, not a preview link that expires."`
}

// Merge returns the record that putting given leaves, when p is the passage
// already stored under its key. The locator is replaced. Quote, Prefix, Suffix,
// ExternalRef and Version are filled in where p has none, and kept where given
// leaves them empty. Where both have a value and the values differ, or given
// names another source, Merge returns a source_mismatch and changes nothing.
//
// The URI is filled in where p has none. A URI that is already set stays,
// whatever given says: SetPassageURI is how a link is changed.
func (p PassageRecord) Merge(given PassageRecord) (PassageRecord, error) {
	merged := p
	merged.Locator = given.Locator
	if merged.URI == "" {
		merged.URI = given.URI
	}
	var fields, differences []string
	fix := func(name string, stored *string, wanted string) {
		switch {
		case wanted == "" || wanted == *stored:
		case *stored == "":
			*stored = wanted
		default:
			fields = append(fields, name)
			differences = append(differences, fmt.Sprintf("%s %s, not %s", name, shown(*stored), shown(wanted)))
		}
	}
	if given.Source != p.Source {
		fields = append(fields, "source")
		differences = append(differences, fmt.Sprintf("source %q, not %q", p.Source, given.Source))
	}
	fix("quote", &merged.Quote, given.Quote)
	fix("prefix", &merged.Prefix, given.Prefix)
	fix("suffix", &merged.Suffix, given.Suffix)
	fix("external_ref", &merged.ExternalRef, given.ExternalRef)
	fix("version", &merged.Version, given.Version)
	if len(fields) > 0 {
		return PassageRecord{}, &Error{
			Code: CodeSourceMismatch,
			Message: fmt.Sprintf("passage %q is already registered with %s. These cannot change once set, because citations were written against them. Register the other evidence under a new key and cite that key",
				p.Key, strings.Join(differences, " and ")),
			Details: map[string]any{"passage": p.Key, "fields": fields, "stored": p},
		}
	}
	return merged, nil
}

// shown quotes a value for an error message, cut short if it is long.
func shown(value string) string {
	const limit = 80
	if runes := []rune(value); len(runes) > limit {
		value = string(runes[:limit]) + "..."
	}
	return fmt.Sprintf("%q", value)
}

// Citation points at a source, or at a place in one. In a page body it is
// written as [@key, locator]. On a relation it is given directly.
type Citation struct {
	// Source is the key that is cited: a source's, or a registered passage's.
	Source string `json:"source" jsonschema:"The key of a registered source, or of a registered passage in one."`
	// Locator says where in the source, such as "p. 34". Its meaning belongs to
	// the reader, or to the host's SourceResolver. A citation of a passage needs
	// none, since the passage has its own.
	Locator string `json:"locator,omitempty" jsonschema:"Where in the source, such as p. 34. A passage key needs none."`
}

// Passage is the cited part of a source, as the host resolved it. It is what a
// SourceResolver returns. A PassageRecord is what the wiki itself keeps.
type Passage struct {
	Text string `json:"text,omitempty"`
	// URI opens the passage for a person.
	URI string `json:"uri,omitempty"`
	// Version is the version the passage was read from. It differs from the
	// source's own version when the source has changed since it was cited.
	Version string `json:"version,omitempty"`
}

// SourceResolver connects sources to a system the host owns. It is optional.
// Without one, a source is only the record stored in the wiki.
//
// With one, the wiki resolves each new citation before a change commits, and
// resolves again whenever a caller asks to read a cited passage. Resolve must
// check that the caller in ctx may see the source. It returns an Error with
// CodeNotFound or CodeForbidden when the citation cannot be used.
//
// A citation of a registered passage is resolved against the passage's source,
// with the locator the citation gives, or the passage's own when it gives none.
type SourceResolver interface {
	Resolve(ctx context.Context, source Source, locator string) (Passage, error)
}
