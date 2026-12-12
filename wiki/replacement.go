package wiki

import (
	"bytes"
	"encoding/json"
	"errors"
)

// Keep the Go string fields (including "" for deletion), but require an
// explicit JSON string. A custom decoder must preserve strict tool decoding.
func decodeReplacement(data []byte, target any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	return dec.Decode(target)
}

func (r *ReplaceText) UnmarshalJSON(data []byte) error {
	var fields struct {
		Old string  `json:"old"`
		New *string `json:"new"`
	}
	if err := decodeReplacement(data, &fields); err != nil {
		return err
	}
	if fields.New == nil {
		return errors.New(`replace_text.new must be a string. Use "" to delete the text`)
	}
	*r = ReplaceText{Old: fields.Old, New: *fields.New}
	return nil
}

func (r *ReplaceSection) UnmarshalJSON(data []byte) error {
	var fields struct {
		Heading string  `json:"heading"`
		Content *string `json:"content"`
	}
	if err := decodeReplacement(data, &fields); err != nil {
		return err
	}
	if fields.Content == nil {
		return errors.New(`replace_section.content must be a string. Use "" to clear the section`)
	}
	*r = ReplaceSection{Heading: fields.Heading, Content: *fields.Content}
	return nil
}
