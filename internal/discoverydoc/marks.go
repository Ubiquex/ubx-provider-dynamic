package discoverydoc

import (
	"regexp"
	"strings"
)

// marks are what a description says of a property in the fixed words of
// https://google.aip.dev/203. The document has no other place for them but the
// readOnly of some.
type marks struct {
	output, input, required, immutable bool
}

// mark is one of the words. They stand at the beginning of a description, one
// after another: "Required. Immutable. The name of the key ring." Compute has
// them in brackets, and an older way to write one is with a colon.
var mark = regexp.MustCompile(`(?i)^\s*\[?(output only|input only|required|immutable|optional|identifier)\s*(?:\]|[.:])[.:]?`)

func marksOf(description string) marks {
	var m marks
	for {
		at := mark.FindStringSubmatchIndex(description)
		if at == nil {
			return m
		}
		switch strings.ToLower(description[at[2]:at[3]]) {
		case "output only":
			m.output = true
		case "input only":
			m.input = true
		case "required":
			m.required = true
		case "immutable":
			m.immutable = true
		}
		description = description[at[1]:]
	}
}

// mutability is x-ms-mutability for the marks, or nil if there is nothing to say.
// It is Azure's word for the same thing.
func (m marks) mutability() []any {
	switch {
	case m.output || !m.immutable && !m.input:
		return nil
	case m.immutable && m.input:
		return []any{"create"}
	case m.immutable:
		return []any{"create", "read"}
	}
	return []any{"create", "update"}
}
