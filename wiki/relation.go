package wiki

import (
	"encoding/json"
	"time"
)

// Link is navigation: a [[slug]] written in a page's current revision. It says
// "see also" and asserts nothing about the world.
type Link struct {
	From PageID `json:"from"`
	// Target is the slug as written.
	Target string `json:"target"`
	// To is the page the target resolves to. It is zero while no such page exists,
	// which makes the target a wanted page.
	To PageID `json:"to,omitzero"`
}

// RelationType is a kind of relation a wiki has registered, such as "owns".
type RelationType struct {
	Name        string `json:"name" jsonschema:"Lower-case letters, digits, _ and -, such as jv_partner."`
	Description string `json:"description,omitempty" jsonschema:"What the relation asserts. Agents read it to choose a type."`
	// InverseLabel names the relation read from the other end, such as "owned_by".
	InverseLabel string `json:"inverse_label,omitempty" jsonschema:"How the relation reads from the other end, such as owned_by. Not for symmetric types."`
	// Symmetric means the relation reads the same from both ends, as "jv_partner"
	// does. A symmetric relation is stored once.
	Symmetric bool `json:"symmetric,omitempty" jsonschema:"The relation reads the same from both ends, as jv_partner does."`
	// FromKinds and ToKinds limit the page kinds at each end. Empty allows any.
	FromKinds []string `json:"from_kinds,omitempty" jsonschema:"The page kinds allowed at the from end. Empty allows any."`
	ToKinds   []string `json:"to_kinds,omitempty" jsonschema:"The page kinds allowed at the to end. Empty allows any."`
	// PropertiesSchema is an optional JSON Schema for a relation's properties.
	PropertiesSchema json.RawMessage `json:"properties_schema,omitempty" jsonschema:"Optional JSON Schema (draft 2020-12) for the properties of relations of this type."`
}

// Relation is a fact about the world: a typed, citable edge between two pages. It
// is never revised in place. A correction ends it and adds another in one change.
type Relation struct {
	ID         RelationID      `json:"id"`
	Type       string          `json:"type"`
	From       PageID          `json:"from"`
	To         PageID          `json:"to"`
	Properties json.RawMessage `json:"properties,omitempty"`
	// ValidFrom and ValidTo are when the relation held in the world. They say
	// nothing about when the wiki recorded it.
	ValidFrom Date       `json:"valid_from,omitempty"`
	ValidTo   Date       `json:"valid_to,omitempty"`
	Note      string     `json:"note,omitempty"`
	Citations []Citation `json:"citations,omitempty"`
	// Created is the change that added the relation.
	Created ChangeID `json:"created"`
	// End is set once the relation has been ended or retracted.
	End *RelationEnd `json:"end,omitempty"`
}

// RelationEnd records how a relation stopped being current.
type RelationEnd struct {
	Change ChangeID  `json:"change"`
	Reason EndReason `json:"reason"`
}

// EndReason separates a change in the world from a mistake in the wiki.
type EndReason string

const (
	// EndReasonEnded means the relation was true and then stopped being true.
	EndReasonEnded EndReason = "ended"
	// EndReasonRetracted means the wiki should never have recorded it.
	EndReasonRetracted EndReason = "retracted"
)

// Date is a calendar day written as YYYY-MM-DD. The empty string means unknown.
type Date string

const dateLayout = "2006-01-02"

// Validate reports whether the date is empty or a real calendar day.
func (d Date) Validate() error {
	if d == "" {
		return nil
	}
	if _, err := time.Parse(dateLayout, string(d)); err != nil {
		return invalid("date %q must be a real day written as YYYY-MM-DD", string(d))
	}
	return nil
}
