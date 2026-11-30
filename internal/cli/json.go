package cli

import (
	"encoding/json"
	"io"
)

// writeJSON is the one place a command turns its report into stdout. Two failures
// made this worth having: a command that printed a progress summary before its
// JSON produced a document no parser can read, and a command that fell back to
// prose when the list was empty produced no document at all — so `| jq` saw
// nothing where it should have seen `[]`.
//
// Everything goes through here so that stdout is either all JSON or all text,
// never a mix.
func writeJSON(out io.Writer, payload any) error {
	encoder := json.NewEncoder(out)
	encoder.SetIndent("", "  ")
	return encoder.Encode(payload)
}

// jsonRow is a payload that is deliberately empty until it has something to say.
// `make([]jsonRow, 0, n)` encodes as `[]`, while a nil slice encodes as `null`;
// a consumer that loops over the result must not have to handle both.
func jsonRows[T any](items []T) []T {
	if items == nil {
		return []T{}
	}
	return items
}
