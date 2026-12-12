package wiki

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/mhpenta/wikidb/markdown"
)

// passageUpdate does for a passage what sourceUpdate does for a source.
type passageUpdate struct {
	input  PassageRecord
	merged PassageRecord
}

func (p *plan) putPassage(passage PassageRecord) error {
	passage.Key, passage.Source = strings.TrimSpace(passage.Key), strings.TrimSpace(passage.Source)
	if !markdown.ValidKey(passage.Key) || len(passage.Key) > maxKeyBytes {
		return invalid(`%q cannot be a passage key. A key is made of letters, digits and _ - . : / and begins and ends with a letter or a digit, such as "acme-10k-2025/customer-concentration"`, passage.Key)
	}
	if _, twice := p.passages[passage.Key]; twice {
		return invalid("passage %q is put twice in this change", passage.Key)
	}
	if source, taken := p.sources[passage.Key]; taken {
		return keyNamesSource(source.merged)
	}
	if slices.ContainsFunc(p.uris, func(change PassageURIChange) bool { return change.Passage == passage.Key }) {
		return invalid("the link of passage %q is set earlier in this change. Put the passage in a change of its own", passage.Key)
	}
	if passage.Source == "" {
		return invalid("passage %q needs the key of the source it is part of", passage.Key)
	}
	passage.Locator, passage.Quote = oneLine(passage.Locator), strings.TrimSpace(passage.Quote)
	passage.ExternalRef, passage.Version, passage.URI = strings.TrimSpace(passage.ExternalRef), strings.TrimSpace(passage.Version), strings.TrimSpace(passage.URI)
	switch {
	case passage.Locator == "":
		return invalid(`passage %q needs a locator that tells a person where in the source it is, such as "Note 10, p. 87"`, passage.Key)
	case passage.Quote == "" && passage.ExternalRef == "":
		return invalid("passage %q needs its exact words as a quote, or an external_ref, to say which passage it is", passage.Key)
	case passage.Quote == "" && passage.Prefix+passage.Suffix != "":
		return invalid("passage %q has a prefix or a suffix, and no quote for them to surround", passage.Key)
	}
	if err := cmp.Or(
		checkText("the locator of a passage", passage.Locator, maxSummaryRunes),
		checkText("the quote of a passage", passage.Quote, maxQuoteRunes),
		checkText("the prefix of a passage", passage.Prefix, maxSummaryRunes),
		checkText("the suffix of a passage", passage.Suffix, maxSummaryRunes),
		checkText("the external_ref of a passage", passage.ExternalRef, maxNoteRunes),
		checkText("the version of a passage", passage.Version, maxSummaryRunes),
		checkText("the uri of a passage", passage.URI, maxNoteRunes),
	); err != nil {
		return err
	}
	// A passage belongs to a document, so its source cannot be a passage.
	if parent, isPassage, err := p.evidence(passage.Source); HasCode(err, CodeUnknownSource) {
		unknown := &Error{
			Code:    CodeUnknownSource,
			Message: fmt.Sprintf("passage %q is part of the source %q, and no source has that key. Register the source with put_source earlier in the same change", passage.Key, passage.Source),
			Details: map[string]any{"passage": passage.Key, "source": passage.Source},
		}
		var coded *Error
		if errors.As(err, &coded) && coded.Details["closest"] != nil {
			unknown.Details["closest"] = coded.Details["closest"]
		}
		return unknown
	} else if err != nil {
		return err
	} else if isPassage != nil {
		return &Error{
			Code:    CodeValidationFailed,
			Message: fmt.Sprintf("%q is itself a passage of the source %q. A passage is part of a source: give %q as the source", isPassage.Key, parent.Key, parent.Key),
			Details: map[string]any{"passage": passage.Key, "source": parent.Key},
		}
	}
	update := passageUpdate{input: passage, merged: passage}
	existing, err := p.storedPassage(passage.Key)
	switch {
	case HasCode(err, CodeNotFound):
		// The key is free unless it names a source.
		if source, err := p.source(passage.Key); err == nil {
			return keyNamesSource(source)
		} else if !HasCode(err, CodeNotFound) {
			return err
		}
	case err != nil:
		return err
	default:
		// The key already names evidence. What says which evidence it is stays,
		// and so does a link that is set.
		merged, err := existing.Merge(passage)
		if err != nil {
			return err
		}
		if merged.Locator != existing.Locator {
			p.warn("passage_updated", "", "passage %q already existed and now has a new locator. Passages keep no history", passage.Key)
		}
		if passage.URI != "" && merged.URI != passage.URI {
			p.warn("passage_uri_kept", "", "passage %q already opens at %s, and putting it again does not change that. To repair its link, use set_passage_uri", passage.Key, merged.URI)
		}
		update.merged = merged
	}
	p.passages[passage.Key] = update
	p.passageOrder = append(p.passageOrder, passage.Key)
	return nil
}

// keyNamesSource refuses to make a passage of a key that names a source.
func keyNamesSource(source Source) error {
	return &Error{
		Code:    CodeSourceMismatch,
		Message: fmt.Sprintf("the key %q already names a source, so it cannot name a passage. Give the passage a key of its own, such as %q", source.Key, source.Key+"/..."),
		Details: map[string]any{"source": source.Key, "stored": source},
	}
}

func (p *plan) setPassageURI(op *SetPassageURI) error {
	key, uri := strings.TrimSpace(op.Passage), strings.TrimSpace(op.URI)
	if key == "" {
		return invalid("set_passage_uri needs the key of a passage")
	}
	if err := checkText("the uri of a passage", uri, maxNoteRunes); err != nil {
		return err
	}
	if _, put := p.passages[key]; put {
		return invalid("passage %q is put in this same change. Give its uri there", key)
	}
	if slices.ContainsFunc(p.uris, func(change PassageURIChange) bool { return change.Passage == key }) {
		return invalid("the link of passage %q is set twice in this change", key)
	}
	stored, err := p.storedPassage(key)
	if HasCode(err, CodeNotFound) {
		if _, err := p.source(key); err == nil {
			return invalid("%q is a source, not a passage. A source's uri says which document it is, and cannot be changed", key)
		}
		missing := &Error{Code: CodeNotFound, Message: fmt.Sprintf("no passage has the key %q", key), Details: map[string]any{"passage": key}}
		if near := suggestSources(p.ctx, p.store, key, nil); len(near) > 0 {
			missing.Message += ". Close matches: " + strings.Join(near, ", ")
			missing.Details["closest"] = near
		}
		return missing
	}
	if err != nil {
		return err
	}
	// Change.Validate has made sure the operation gives a URI or asks for the
	// link to be removed, so an empty URI here means remove.
	if stored.URI == uri {
		if uri == "" {
			return invalid("passage %q has no link to remove", key)
		}
		return invalid("passage %q already opens at %s", key, uri)
	}
	p.uris = append(p.uris, PassageURIChange{Passage: key, From: stored.URI, To: uri})
	return nil
}

// preload reuses keys to fill the committed side of the draft. Leave resolution,
// validation and suggestions to cite, in the original citation order.
func (p *plan) preload(keys []string) error {
	reader, ok := p.store.(evidenceReader)
	if !ok || len(keys) == 0 {
		return nil
	}
	missing := keys[:0] // keys is scratch space owned by the caller
	for _, raw := range keys {
		key := strings.TrimSpace(raw)
		if p.lookedUp[key] || p.sources[key].merged.Key != "" || p.passages[key].merged.Key != "" ||
			len(key) > maxKeyBytes || !markdown.ValidKey(key) {
			continue
		}
		p.lookedUp[key] = true
		missing = append(missing, key)
	}
	if len(missing) == 0 {
		return nil
	}
	sources, passages, err := reader.LookupEvidence(p.ctx, missing)
	if err != nil {
		return err
	}
	maps.Copy(p.stored, sources)
	maps.Copy(p.storedPassages, passages)
	for key := range sources {
		p.lookedUp[key] = true
	}
	return nil
}

func (p *plan) preloadCitations(citations []Citation) error {
	keys := make([]string, len(citations))
	for i, c := range citations {
		keys[i] = c.Source
	}
	return p.preload(keys)
}

// storedPassage reads the committed record for a passage.
func (p *plan) storedPassage(key string) (PassageRecord, error) {
	if passage, ok := p.storedPassages[key]; ok {
		return passage, nil
	}
	if p.lookedUp[key] {
		return PassageRecord{}, &Error{Code: CodeNotFound, Message: fmt.Sprintf("passage %q was not found", key)}
	}
	passage, err := p.store.Passage(p.ctx, key)
	if err == nil {
		p.storedPassages[key] = passage
	}
	return passage, err
}

// evidence finds what a key names, in the change first and then in the wiki:
// a source, or a passage and the source it is part of.
func (p *plan) evidence(key string) (Source, *PassageRecord, error) {
	passage, isPassage := PassageRecord{}, false
	if update, ok := p.passages[key]; ok {
		passage, isPassage = update.merged, true
	} else if _, ok := p.sources[key]; !ok && p.stored[key].Key == "" {
		stored, err := p.storedPassage(key)
		if err != nil && !HasCode(err, CodeNotFound) {
			return Source{}, nil, err
		}
		passage, isPassage = stored, err == nil
	}
	if isPassage {
		source, err := p.source(passage.Source)
		if err != nil {
			return Source{}, nil, fmt.Errorf("source %q of passage %q: %w", passage.Source, key, err)
		}
		return source, &passage, nil
	}
	source, err := p.source(key)
	if HasCode(err, CodeNotFound) {
		unknown := &Error{
			Code:    CodeUnknownSource,
			Message: fmt.Sprintf("no source or passage has the key %q. Register it with put_source or put_passage earlier in the same change", key),
			Details: map[string]any{"source": key},
		}
		if near := suggestSources(p.ctx, p.store, key, slices.Concat(p.sourceOrder, p.passageOrder)); len(near) > 0 {
			unknown.Message += ", or cite one of: " + strings.Join(near, ", ")
			unknown.Details["closest"] = near
		}
		return Source{}, nil, unknown
	}
	return source, nil, err
}

// cite checks one citation. Its key must be registered, as a source or as a
// passage. A citation that is new is also shown to the host's resolver, which
// can refuse it.
func (p *plan) cite(citation Citation, isNew bool) error {
	source, passage, err := p.evidence(citation.Source)
	if err != nil {
		return err
	}
	resolver := p.service.resolver
	if resolver == nil || !isNew || p.resolved[citation] {
		return nil
	}
	if _, err := resolver.Resolve(p.ctx, source, resolvedLocator(citation.Locator, passage)); err != nil {
		written := "[@" + citation.Source + "]"
		if citation.Locator != "" {
			written = "[@" + citation.Source + ", " + citation.Locator + "]"
		}
		var coded *Error
		if !errors.As(err, &coded) {
			return fmt.Errorf("resolve citation %s: %w", written, err)
		}
		return &Error{
			Code:    coded.Code,
			Message: fmt.Sprintf("the citation %s cannot be used: %s", written, coded.Message),
			Details: map[string]any{"source": citation.Source, "locator": citation.Locator},
		}
	}
	p.resolved[citation] = true
	return nil
}

// resolvedLocator is the locator a host's resolver is asked about: the one a
// citation gives, or the cited passage's own when the citation gives none.
func resolvedLocator(locator string, passage *PassageRecord) string {
	if locator == "" && passage != nil {
		return passage.Locator
	}
	return locator
}
