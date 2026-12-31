// Package unsent is how a provider says that a change was refused before any
// request of it left.
package unsent

import "github.com/hashicorp/terraform-plugin-go/tfprotov6"

// Mark is that in the answer to an ApplyResourceChange, in Private, which nobody
// shows. ubx reads it beside an error, and from its own providers only. It then
// records that nothing happened, and doesn't ask a person to look (ADR 0024).
//
// So it is a promise: no request that makes, changes or deletes something has
// left. Reads may have. A mark that is wrong makes two of something, and a
// missing one only costs a look. If there is a doubt, there is no mark.
const Mark = `{"ubx":{"sent":false}}`

// Refuse is the answer to a change that nothing was sent for.
func Refuse(summary, detail string) (*tfprotov6.ApplyResourceChangeResponse, error) {
	return &tfprotov6.ApplyResourceChangeResponse{
		Private:     []byte(Mark),
		Diagnostics: []*tfprotov6.Diagnostic{{Severity: tfprotov6.DiagnosticSeverityError, Summary: summary, Detail: detail}},
	}, nil
}
