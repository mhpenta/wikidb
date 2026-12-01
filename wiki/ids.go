package wiki

import (
	"fmt"

	"github.com/google/uuid"
)

// ID is a UUIDv7 tagged with the kind of thing it identifies. The tag makes it a
// compile error to pass, say, a ChangeID where a PageID is expected.
//
// Agents rarely see these. They address a page by slug and a source by key. A
// revision has no ID: it is its page and a number.
type ID[K any] uuid.UUID

type (
	wikiKind     struct{}
	pageKind     struct{}
	relationKind struct{}
	changeKind   struct{}
)

type (
	WikiID     = ID[wikiKind]
	PageID     = ID[pageKind]
	RelationID = ID[relationKind]
	ChangeID   = ID[changeKind]
)

// NewID returns a new time-ordered ID, such as NewID[PageID]().
func NewID[T ~[16]byte]() (T, error) {
	id, err := uuid.NewV7()
	if err != nil {
		return T{}, fmt.Errorf("generate id: %w", err)
	}
	return T(id), nil
}

// ParseID reads an ID from its text form.
func ParseID[T ~[16]byte](s string) (T, error) {
	id, err := uuid.Parse(s)
	if err != nil {
		return T{}, fmt.Errorf("parse id %q: %w", s, err)
	}
	return T(id), nil
}

func (id ID[K]) String() string { return uuid.UUID(id).String() }

// IsZero reports whether the ID was never set.
func (id ID[K]) IsZero() bool { return id == ID[K]{} }

func (id ID[K]) MarshalText() ([]byte, error) { return uuid.UUID(id).MarshalText() }

func (id *ID[K]) UnmarshalText(text []byte) error {
	var parsed uuid.UUID
	if err := parsed.UnmarshalText(text); err != nil {
		return err
	}
	*id = ID[K](parsed)
	return nil
}
