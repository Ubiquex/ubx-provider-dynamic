package names

import (
	"reflect"
	"testing"
)

func TestKeepHidden(t *testing.T) {
	tree := Tree{
		"id": {Real: "Id"}, "secret": {Real: "Secret", WriteOnly: true},
		"in": {Real: "In", Children: Tree{"a": {Real: "A"}, "secret": {Real: "Secret", WriteOnly: true}}},
	}
	e := func(id, secret any) map[string]any { return map[string]any{"id": id, "secret": secret} }
	type m = map[string]any
	for _, c := range []struct {
		what             string
		shown, had, want any
	}{
		{"nothing is known", m{"id": "1"}, m(nil), m{"id": "1", "secret": nil}},
		{"the API shows it after all", e("1", "new"), e("1", "old"), e("1", "new")},
		{"an object of hidden things that the API leaves out", m{"id": "1"}, m{"in": m{"a": nil, "secret": "x"}}, m{"id": "1", "secret": nil, "in": m{"a": nil, "secret": "x"}}},
		{"an object that nobody wrote anything into", m{"id": "1"}, m{"in": m{"a": nil, "secret": nil}}, m{"id": "1", "secret": nil, "in": m{"a": nil, "secret": nil}}},
		{"an object that is gone", m{"id": "1"}, m{"in": m{"a": "1", "secret": "x"}}, m{"id": "1", "secret": nil}},
		{"another order", []any{m{"id": "2"}, m{"id": "1"}}, []any{e("1", "x"), e("2", "y")}, []any{e("2", "y"), e("1", "x")}},
		{"one more", []any{m{"id": "0"}, m{"id": "1"}}, []any{e("1", "x")}, []any{m{"id": "0"}, e("1", "x")}},
		{"one that was changed elsewhere", []any{m{"id": "1"}, m{"id": "3"}}, []any{e("1", "x"), e("2", "y")}, []any{e("1", "x"), e("3", "y")}},
		{"twice the same", []any{m{"id": "1"}, m{"id": "1"}}, []any{e("1", "x"), e("1", "y")}, []any{e("1", "x"), e("1", "y")}},
	} {
		if got := KeepHidden(c.shown, c.had, tree); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: got %v, want %v", c.what, got, c.want)
		}
	}
}
