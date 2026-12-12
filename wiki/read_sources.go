package wiki

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// CitedSource is a source, with what is known about the part of it that was
// asked for.
type CitedSource struct {
	// Source is the source the key names. When the key names a registered
	// passage, it is the source the passage is part of.
	Source
	// Registered is the registered passage, when the key names one. It holds
	// the passage's own key, its locator, and the URI that opens it, if any.
	Registered *PassageRecord `json:"registered_passage,omitempty"`
	// Passage is the cited text as the host resolved it, when the host
	// supplied a SourceResolver.
	Passage *Passage `json:"passage,omitempty"`
}

// evidence finds what a citation key names in a wiki: a source, or a
// registered passage and the source it is part of. It returns not_found for a
// key that names neither.
func evidence(ctx context.Context, store WikiStore, key string) (Source, *PassageRecord, error) {
	source, err := store.Source(ctx, key)
	if !HasCode(err, CodeNotFound) {
		return source, nil, err
	}
	passage, err := store.Passage(ctx, key)
	if err != nil {
		return Source{}, nil, err
	}
	if source, err = store.Source(ctx, passage.Source); err != nil {
		return Source{}, nil, fmt.Errorf("source %q of passage %q: %w", passage.Source, key, err)
	}
	return source, &passage, nil
}

// Optional extension for stores that support batched evidence reads. Each
// result map is keyed by the record's own key and includes passage parents.
type evidenceReader interface {
	LookupEvidence(context.Context, []string) (map[string]Source, map[string]PassageRecord, error)
}

func (view *PageView) addEvidence(ctx context.Context, store WikiStore, keys []string) error {
	if len(keys) == 0 {
		return nil
	}
	// Each of the two lists has its own cap. One further distinct
	// key suffices to detect truncation, even with repeated locators.
	const limit = 2*readSources + 1
	distinct := make([]string, 0, min(len(keys), limit))
	seen := make(map[string]bool)
	for _, key := range keys {
		if !seen[key] {
			seen[key] = true
			distinct = append(distinct, key)
			if len(distinct) == limit {
				break
			}
		}
	}
	var sources map[string]Source
	var passages map[string]PassageRecord
	var err error
	if reader, ok := store.(evidenceReader); ok {
		sources, passages, err = reader.LookupEvidence(ctx, distinct)
		if err != nil {
			return err
		}
	}
	clear(seen)
	for _, key := range distinct {
		source, found := sources[key]
		var passage *PassageRecord
		if row, ok := passages[key]; ok {
			passage = &row
			source, found = sources[row.Source]
		}
		if !found {
			source, passage, err = evidence(ctx, store, key)
			if err != nil {
				return err
			}
		}
		if (passage != nil && len(view.Passages) == readSources) || (!seen[source.Key] && len(view.Sources) == readSources) {
			view.SourcesTruncated = true
			break
		}
		if passage != nil {
			view.Passages = append(view.Passages, *passage)
		}
		if !seen[source.Key] {
			seen[source.Key] = true
			view.Sources = append(view.Sources, source)
		}
	}
	return nil
}

// unknownKey is the error for a key that names no source and no passage.
func unknownKey(ctx context.Context, store WikiStore, key string) error {
	missing := &Error{Code: CodeNotFound, Message: fmt.Sprintf("no source or passage has the key %q", key), Details: map[string]any{"source": key}}
	if near := suggestSources(ctx, store, key, nil); len(near) > 0 {
		missing.Message += ". Close matches: " + strings.Join(near, ", ")
		missing.Details["closest"] = near
	}
	return missing
}

// Source returns a source by its key, or by the key of a passage registered
// in it. For a passage, the result holds the passage and the source it is part
// of, so a caller has both places a reader can be sent.
//
// When the host supplied a SourceResolver, Source also returns the text the
// locator points at, which the resolver may refuse to a caller who is not
// allowed to see it. A passage's own locator is used when none is given.
func (s *Service) Source(ctx context.Context, wiki, key, locator string) (CitedSource, error) {
	in, err := s.open(ctx, wiki, PermissionRead)
	if err != nil {
		return CitedSource{}, err
	}
	key = strings.TrimSpace(key)
	if err := checkText("the source key", key, 0); err != nil {
		return CitedSource{}, err
	}
	if err := checkText("the locator", locator, 0); err != nil {
		return CitedSource{}, err
	}
	source, registered, err := evidence(ctx, in.store, key)
	if HasCode(err, CodeNotFound) {
		return CitedSource{}, unknownKey(ctx, in.store, key)
	}
	if err != nil {
		return CitedSource{}, err
	}
	cited := CitedSource{Source: source, Registered: registered}
	if s.resolver == nil {
		return cited, nil
	}
	passage, err := s.resolver.Resolve(ctx, source, resolvedLocator(oneLine(locator), registered))
	if err != nil {
		var coded *Error
		if errors.As(err, &coded) {
			return CitedSource{}, coded
		}
		return CitedSource{}, fmt.Errorf("resolve source %s: %w", key, err)
	}
	cited.Passage = &passage
	return cited, nil
}

// Sources lists a wiki's sources in key order. The passages registered in
// them are not listed: Passages lists those of one source.
func (s *Service) Sources(ctx context.Context, wiki string, list ListRequest) (List[Source], error) {
	in, err := s.open(ctx, wiki, PermissionRead)
	if err != nil {
		return List[Source]{}, err
	}
	return in.store.ListSources(ctx, list)
}

// Passages lists the passages registered in one source, in key order. An
// agent reads it before registering a passage, to cite one that exists.
func (s *Service) Passages(ctx context.Context, wiki, source string, list ListRequest) (List[PassageRecord], error) {
	in, err := s.open(ctx, wiki, PermissionRead)
	if err != nil {
		return List[PassageRecord]{}, err
	}
	source = strings.TrimSpace(source)
	if err := checkText("the source key", source, 0); err != nil {
		return List[PassageRecord]{}, err
	}
	found, passage, err := evidence(ctx, in.store, source)
	if HasCode(err, CodeNotFound) {
		return List[PassageRecord]{}, unknownKey(ctx, in.store, source)
	}
	if err != nil {
		return List[PassageRecord]{}, err
	}
	if passage != nil {
		return List[PassageRecord]{}, invalid("%q is a passage of the source %q. Passages are listed for a source: give %q", source, found.Key, found.Key)
	}
	return in.store.Passages(ctx, found.Key, list)
}
