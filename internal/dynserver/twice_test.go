package dynserver

import (
	"strings"
	"testing"

	"github.com/ubiquex/ubx-provider-dynamic/internal/restexec"
)

// A create whose answer is lost isn't sent again if that could make a second
// thing, and ubx hears that nobody knows how it ended: an error, and neither a
// diagnostic nor a state.
func TestACreateNeverMakesTwo(t *testing.T) {
	post := made("thing_id", "string", thing(hasSize), thing(hasID+`, `+hasSize), thing(hasID+`, `+hasSize))
	put := one(thing(hasSize), "", thing(hasSize))
	const dunno = "nobody knows whether the API made a test_o_thing"
	ok := says{200, nil, `{"id": "a7", "size": 1}`}
	for _, c := range []struct {
		does, spec, at string
		first          says
		sent           int
		says           string
	}{
		{"a POST, and the connection is lost", post, "POST /o/mine/things", says{}, 1, dunno},
		{"a POST with a 502", post, "POST /o/mine/things", says{502, nil, `{}`}, 1, dunno},
		{"a POST with a 503", post, "POST /o/mine/things", says{503, nil, `{}`}, 1, dunno},
		{"a POST with a 503 that says when", post, "POST /o/mine/things", says{503, map[string]string{"Retry-After": "0"}, `{}`}, 2, ""},
		{"a POST with a 429", post, "POST /o/mine/things", says{429, nil, `{}`}, 2, ""},
		{"a PUT to the address of the thing", put, "PUT /things/a", says{}, 2, ""},
	} {
		x := newAPI(t, c.spec)
		x.script(map[string][]says{c.at: {c.first, ok}, "GET /o/mine/things/a7": {ok}, "GET /things/a": {ok}})
		x.rt.Client.Retry = restexec.RetryPolicy{MaxAttempts: 3, InitialBackoff: 1, MaxBackoff: 1}
		wants := object{"org": "mine", "size": 1, "thing_id": "?"}
		if c.spec == put {
			wants = object{"thing": "a", "size": 1}
		}
		resp, err := x.s.ApplyResourceChange(t.Context(), x.creates(wants))
		if n := x.asked(c.at); n != c.sent {
			t.Errorf("%s: it was sent %d times, want %d", c.does, n, c.sent)
		}
		if c.says == "" && (err != nil || len(resp.Diagnostics) > 0) || c.says != "" && (err == nil || !strings.Contains(err.Error(), c.says)) {
			t.Errorf("%s: the create says %v %v, want %q", c.does, resp, err, c.says)
		}
	}
}
