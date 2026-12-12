package wiki

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/mhpenta/wikidb/markdown"
)

// ApplyEdits returns content with the edits applied in order. Each edit works on
// the result of the one before it. The content passed in is not changed.
//
// load returns the content of an earlier revision of the same page, and is called
// only for revert_to.
//
// An edit that cannot be applied returns an error an agent can act on. It names
// the edit by its position, counting from zero, and carries what is needed to fix
// it: the places an ambiguous text matched, or the headings the page does have.
// Edits that leave the content as it was are refused too, since a revision that
// changes nothing only adds noise to the history.
func ApplyEdits(content Content, edits []Edit, load func(revision int) (Content, error)) (Content, error) {
	return applyEdits(content, edits, load, false)
}

// The planner normalizes and limits incoming properties at the assignment.
// Leave the public editing helper independent of storage normalization.
func applyEdits(content Content, edits []Edit, load func(int) (Content, error), cleanProperties bool) (Content, error) {
	if len(edits) == 0 {
		return Content{}, invalid("an edit needs at least one change to make")
	}
	result := content
	for i, edit := range edits {
		if err := exactlyOne(edit, "edit", i); err != nil {
			return Content{}, err
		}
		var err error
		if result, err = applyEdit(result, edit, i, load); err != nil {
			return Content{}, err
		}
		if cleanProperties && edit.SetProperties != nil {
			result.Properties, err = cleanObject("the properties", result.Properties, MaxPropertiesBytes)
			if err != nil {
				return Content{}, err
			}
		}
	}
	if sameContent(result, content) {
		return Content{}, invalid("the edits leave the page exactly as it was")
	}
	return result, nil
}

func applyEdit(content Content, edit Edit, index int, load func(int) (Content, error)) (Content, error) {
	var err error
	switch {
	case edit.ReplaceText != nil:
		if edit.ReplaceText.Old == "" {
			return Content{}, invalid("edit %d: replace_text needs the old text to find", index)
		}
		if edit.ReplaceText.Old == edit.ReplaceText.New {
			return Content{}, invalid("edit %d: replace_text has the same old and new text", index)
		}
		content.Body, err = markdown.ReplaceText(content.Body, edit.ReplaceText.Old, edit.ReplaceText.New)
	case edit.ReplaceSection != nil:
		if strings.TrimSpace(edit.ReplaceSection.Heading) == "" {
			return Content{}, invalid("edit %d: replace_section needs a heading", index)
		}
		content.Body, err = markdown.ReplaceSection(content.Body, edit.ReplaceSection.Heading, edit.ReplaceSection.Content)
	case edit.Append != nil:
		if strings.TrimSpace(edit.Append.Text) == "" {
			return Content{}, invalid("edit %d: append needs text to add", index)
		}
		content.Body, err = markdown.Append(content.Body, edit.Append.Section, edit.Append.Text)
	case edit.SetBody != nil:
		content.Body = *edit.SetBody
	case edit.SetTitle != nil:
		if strings.TrimSpace(*edit.SetTitle) == "" {
			return Content{}, invalid("edit %d: a page needs a title", index)
		}
		content.Title = strings.TrimSpace(*edit.SetTitle)
	case edit.SetSummary != nil:
		content.Summary = strings.TrimSpace(*edit.SetSummary)
	case edit.SetAliases != nil:
		content.Aliases = slices.Clone(*edit.SetAliases)
	case edit.SetTags != nil:
		content.Tags = slices.Clone(*edit.SetTags)
	case edit.SetProperties != nil:
		properties := bytes.TrimSpace(edit.SetProperties)
		switch {
		case string(properties) == "null":
			content.Properties = nil
		case json.Valid(properties) && properties[0] == '{':
			content.Properties = slices.Clone(json.RawMessage(properties))
		default:
			return Content{}, invalid("edit %d: set_properties needs a JSON object, or null to clear them", index)
		}
	case edit.RevertTo != nil:
		if *edit.RevertTo < 1 {
			return Content{}, invalid("edit %d: revert_to needs a revision number, starting at 1", index)
		}
		if load == nil {
			return Content{}, invalid("edit %d: revert_to cannot be used here", index)
		}
		// The loader's error is returned as it is: it already says which revision
		// is missing.
		return load(*edit.RevertTo)
	}
	if err != nil {
		return Content{}, editError(index, err)
	}
	return content, nil
}

// editError turns what the markdown package found into an error for an agent.
func editError(index int, err error) error {
	var (
		noText    *markdown.TextNotFoundError
		manyTexts *markdown.AmbiguousTextError
	)
	switch {
	case errors.As(err, &noText):
		message := fmt.Sprintf("edit %d: the old text is not in the page body. Read the page again and copy the text exactly", index)
		if noText.WhitespaceDiffers {
			message = fmt.Sprintf("edit %d: the old text is in the page body only if spaces and line breaks are ignored. Copy them exactly as the page has them", index)
		}
		return &Error{Code: CodeTextNotFound, Message: message, Details: map[string]any{"edit": index, "whitespace_differs": noText.WhitespaceDiffers}}
	case errors.As(err, &manyTexts):
		matches := make([]map[string]any, len(manyTexts.Matches))
		for i, match := range manyTexts.Matches {
			matches[i] = map[string]any{"line": match.Line, "context": match.Context}
		}
		return &Error{
			Code:    CodeAmbiguousText,
			Message: fmt.Sprintf("edit %d: the old text appears %d times in the page body. Include more of the text around it, so that it matches one place", index, manyTexts.Count),
			Details: map[string]any{"edit": index, "count": manyTexts.Count, "matches": matches},
		}
	}
	if coded, ok := sectionError(err); ok {
		coded.Message = fmt.Sprintf("edit %d: %s", index, coded.Message)
		if coded.Code == CodeAmbiguousText {
			coded.Message += ", or use replace_text"
		}
		coded.Details["edit"] = index
		return coded
	}
	return err
}

// sameContent compares properties as JSON, so spacing and the order of keys are
// not a change. Postgres hands JSON back in an order of its own.
func sameContent(a, b Content) bool {
	return a.Title == b.Title && a.Summary == b.Summary && a.Body == b.Body &&
		slices.Equal(a.Aliases, b.Aliases) && slices.Equal(a.Tags, b.Tags) &&
		bytes.Equal(canonical(a.Properties), canonical(b.Properties))
}
