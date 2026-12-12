package wiki

import (
	"bytes"
	"cmp"
	"fmt"
	"strings"

	"github.com/mhpenta/wikidb/markdown"
)

// sourceUpdate keeps the input for the commit and the merged record for
// citations resolved while planning.
type sourceUpdate struct {
	input  Source
	merged Source
}

func (p *plan) putSource(source Source) error {
	source.Key = strings.TrimSpace(source.Key)
	if !markdown.ValidKey(source.Key) || len(source.Key) > maxKeyBytes {
		return invalid(`%q cannot be a source key. A key is made of letters, digits and _ - . : / and begins and ends with a letter or a digit, such as "acme-10k-2025"`, source.Key)
	}
	if _, twice := p.sources[source.Key]; twice {
		return invalid("source %q is put twice in this change", source.Key)
	}
	if passage, taken := p.passages[source.Key]; taken {
		return keyNamesPassage(passage.merged)
	}
	source.Title = oneLine(source.Title)
	if source.Title == "" {
		return invalid("source %q needs a title", source.Key)
	}
	source.URI, source.ExternalRef, source.Version = strings.TrimSpace(source.URI), strings.TrimSpace(source.ExternalRef), strings.TrimSpace(source.Version)
	if err := cmp.Or(
		checkText("the title of a source", source.Title, maxSummaryRunes),
		checkText("the uri of a source", source.URI, maxNoteRunes),
		checkText("the external_ref of a source", source.ExternalRef, maxNoteRunes),
		checkText("the version of a source", source.Version, maxSummaryRunes),
	); err != nil {
		return err
	}
	var err error
	if source.Metadata, err = cleanObject("the metadata of a source", source.Metadata, MaxPropertiesBytes); err != nil {
		return err
	}
	update := sourceUpdate{input: source, merged: source}
	existing, err := p.source(source.Key)
	switch {
	case HasCode(err, CodeNotFound):
		// The key is free unless it names a passage.
		if passage, err := p.storedPassage(source.Key); err == nil {
			return keyNamesPassage(passage)
		} else if !HasCode(err, CodeNotFound) {
			return err
		}
	case err != nil:
		return err
	default:
		// The key already names a document. What says which document it is
		// stays, and the rest is brought up to date.
		merged, err := existing.Merge(source)
		if err != nil {
			return err
		}
		if merged.Title != existing.Title || !bytes.Equal(canonical(merged.Metadata), canonical(existing.Metadata)) {
			p.warn("source_updated", "", "source %q already existed and now has a new title or metadata. Sources keep no history", source.Key)
		}
		update.merged = merged
	}
	p.sources[source.Key] = update
	p.sourceOrder = append(p.sourceOrder, source.Key)
	return nil
}

// keyNamesPassage refuses to make a source of a key that names a passage.
func keyNamesPassage(passage PassageRecord) error {
	return &Error{
		Code:    CodeSourceMismatch,
		Message: fmt.Sprintf("the key %q already names a passage of the source %q, so it cannot name a source. Give the source a key of its own", passage.Key, passage.Source),
		Details: map[string]any{"passage": passage.Key, "stored": passage},
	}
}

// source finds a source the change put, or one the wiki has.
func (p *plan) source(key string) (Source, error) {
	if update, ok := p.sources[key]; ok {
		return update.merged, nil
	}
	if source, ok := p.stored[key]; ok {
		return source, nil
	}
	if p.lookedUp[key] {
		return Source{}, &Error{Code: CodeNotFound, Message: fmt.Sprintf("source %q was not found", key)}
	}
	source, err := p.store.Source(p.ctx, key)
	if err == nil {
		p.stored[key] = source
	}
	return source, err
}
