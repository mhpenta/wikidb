package wiki

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"strings"
	"unicode"
)

const (
	// conflictDiffLines is how much of a body diff a conflict carries.
	conflictDiffLines = 60
	conflictContext   = 2
)

// Apply makes a change to a wiki. It needs PermissionWrite and PermissionRead.
//
// Either every operation is applied or none is. Apply works the whole change
// out first, against the wiki as it stands: it resolves slugs to pages, applies
// edits to the revisions they expect, reads links and citations from each new
// body, and checks slugs, names, kinds, schemas, sources and relations. Only
// then does it ask the store to commit, in one transaction. The store checks
// again whatever another writer could have changed in between.
//
// An error is a *Error whose code and details say how to fix the change. When
// the change has more than one operation, the message names the operation that
// failed, counting from zero, and the details carry its position.
//
// A dry run does all of the above except the commit, and returns the result the
// change would have. It reports no relation IDs, since none were made. In their
// place it carries a Preview: a diff of each page the change would write, and
// the relations it would add and end, for whoever reviews the change.
//
// With an idempotency key, a change that was already committed is not made
// again: Apply returns the first result, marked as replayed. This holds even
// when the wiki has moved on and the change would no longer apply.
func (s *Service) Apply(ctx context.Context, wiki string, change Change) (ChangeResult, error) {
	in, err := s.open(ctx, wiki, PermissionWrite)
	if err != nil {
		return ChangeResult{}, err
	}
	// Previews, conflicts, and even successful replays can disclose stored data.
	if err := s.authorizer.Authorize(ctx, in.principal, in.wiki, PermissionRead); err != nil {
		return ChangeResult{}, err
	}
	if err := change.Validate(); err != nil {
		return ChangeResult{}, err
	}
	if count := len(change.Operations); count > s.limits.MaxOperations {
		return ChangeResult{}, &Error{
			Code:    CodeLimitExceeded,
			Message: fmt.Sprintf("a change holds at most %d operations, and this one has %d. Split it into several changes", s.limits.MaxOperations, count),
			Details: map[string]any{"size": count, "limit": s.limits.MaxOperations},
		}
	}
	change.Reason = oneLine(change.Reason)
	if err := checkText("the reason", change.Reason, maxReasonRunes); err != nil {
		return ChangeResult{}, err
	}
	if err := checkKey(change.IdempotencyKey); err != nil {
		return ChangeResult{}, err
	}
	var stamp []byte
	canReplay := change.IdempotencyKey != "" && !change.DryRun
	if canReplay {
		if stamp, err = fingerprint(in.principal.Actor, change); err != nil {
			return ChangeResult{}, err
		}
		// A retry is answered before the change is worked out again. By now the
		// wiki has moved on, and the same change would no longer apply.
		if result, found, err := in.store.FindChange(ctx, change.IdempotencyKey, stamp); err != nil || found {
			return result, err
		}
	}

	p := newPlan(ctx, s, in.store)
	prepared, err := p.prepare(change.Operations)
	if err != nil {
		if canReplay {
			// The first attempt may have committed after the lookup above.
			if result, found, lookupErr := in.store.FindChange(ctx, change.IdempotencyKey, stamp); lookupErr != nil || found {
				return result, lookupErr
			}
		}
		return ChangeResult{}, err
	}
	if change.DryRun {
		result := prepared.Result
		result.DryRun, result.RelationsAdded = true, nil
		if result.Preview, err = p.preview(); err != nil {
			return ChangeResult{}, err
		}
		return result, nil
	}
	if stamp == nil {
		if stamp, err = fingerprint(in.principal.Actor, change); err != nil {
			return ChangeResult{}, err
		}
	}
	if prepared.ID, err = NewID[ChangeID](); err != nil {
		return ChangeResult{}, err
	}
	if p.kinds != nil || p.types != nil {
		prepared.ExpectedVocabulary = &in.wiki.VocabularyVersion
	}
	prepared.Principal = in.principal
	prepared.Reason = change.Reason
	prepared.IdempotencyKey = change.IdempotencyKey
	prepared.Fingerprint = stamp
	result, err := in.store.Commit(ctx, prepared)
	if err != nil {
		return ChangeResult{}, s.explain(ctx, in.store, err)
	}
	if s.afterCommit != nil && !result.Replayed {
		if err := s.afterCommit(ctx, in.wiki.ID, result.Seq); err != nil {
			result.Warnings = append(result.Warnings, Warning{
				Code: "after_commit_failed", Message: "The change was saved. A post-commit action failed.",
			})
		}
	}
	return result, nil
}

func checkKey(key string) error {
	if key == "" {
		return nil
	}
	if len(key) > maxKeyBytes {
		return &Error{
			Code:    CodeLimitExceeded,
			Message: fmt.Sprintf("an idempotency key has at most %d bytes", maxKeyBytes),
			Details: map[string]any{"size": len(key), "limit": maxKeyBytes},
		}
	}
	if err := checkText("the idempotency key", key, 0); err != nil {
		return err
	}
	if strings.IndexFunc(key, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 {
		return invalid("an idempotency key cannot hold spaces or line breaks")
	}
	return nil
}

// fingerprint identifies what a change asks for, and who asks. A retry has the
// same fingerprint however its JSON was laid out. The caller is part of it, so
// one caller's key can never return another caller's result.
func fingerprint(actor string, change Change) ([]byte, error) {
	encoded, err := json.Marshal(struct {
		Actor      string      `json:"actor"`
		Reason     string      `json:"reason"`
		Operations []Operation `json:"operations"`
	}{actor, change.Reason, change.Operations})
	if err != nil {
		return nil, invalid("the change holds properties or metadata that are not valid JSON")
	}
	value, err := decodeExact(encoded)
	if err != nil {
		return nil, fmt.Errorf("fingerprint change: %w", err)
	}
	canonicalInner, err := encodeCanonical(value)
	if err != nil {
		return nil, fmt.Errorf("fingerprint change: %w", err)
	}
	sum := sha256.Sum256(canonicalInner)
	return sum[:], nil
}

// located says which operation of a change an error came from. A change with
// one operation needs no telling.
func located(err error, index int, kind string, operations int) error {
	var coded *Error
	if operations < 2 || !errors.As(err, &coded) {
		return err
	}
	details := maps.Clone(coded.Details)
	if details == nil {
		details = map[string]any{}
	}
	details["operation"] = index
	return &Error{Code: coded.Code, Message: fmt.Sprintf("operation %d (%s): %s", index, kind, coded.Message), Details: details}
}

// explain adds to a conflict the store found at commit what a conflict found
// while planning carries, so both read the same to an agent.
func (s *Service) explain(ctx context.Context, store WikiStore, err error) error {
	var coded *Error
	if !errors.As(err, &coded) || coded.Code != CodeConflict {
		return err
	}
	slug, _ := coded.Details["page"].(string)
	expected, _ := coded.Details["expected_revision"].(int)
	if slug == "" || expected < 1 {
		return err
	}
	page, lookupErr := store.PageBySlug(ctx, slug)
	if lookupErr != nil {
		return err
	}
	return s.conflict(ctx, store, page, expected)
}

// conflict is the error for an edit based on a revision that is no longer
// current. It carries what an agent needs to make the edit again without
// rereading the page: which parts changed since its revision, and a bounded
// diff of the body.
func (s *Service) conflict(ctx context.Context, store WikiStore, page Page, expected int) error {
	refused := &Error{
		Code:    CodeConflict,
		Message: fmt.Sprintf("page %q is at revision %d, not %d. Make the edit again on the current revision", page.Slug, page.Revision, expected),
		Details: map[string]any{"page": page.Slug, "current_revision": page.Revision, "expected_revision": expected},
	}
	if expected > page.Revision {
		refused.Message = fmt.Sprintf("page %q has no revision %d. It is at revision %d", page.Slug, expected, page.Revision)
		return refused
	}
	// The rest is a help, so a failure to load it leaves the plain conflict.
	base, err := store.Revision(ctx, page.ID, expected)
	if err != nil {
		return refused
	}
	current, err := store.Revision(ctx, page.ID, page.Revision)
	if err != nil {
		return refused
	}
	refused.Details["changed"], _ = compare(base.Content, current.Content)
	if base.Body != current.Body {
		diff, truncated := diffLines(base.Body, current.Body, conflictContext, conflictDiffLines)
		refused.Details["body_diff"] = diff
		if truncated {
			refused.Details["body_diff_truncated"] = true
		}
	}
	return refused
}
