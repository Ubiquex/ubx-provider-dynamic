package restexec

import "testing"

func TestBuildPath(t *testing.T) {
	const template = "/{scope}/locks/{name}"
	for _, c := range []struct{ scope, name, want string }{
		{"/subscriptions/1/resourceGroups/a b", "n", "/subscriptions/1/resourceGroups/a%20b/locks/n"},
		{"subscriptions/1", "a/b?c#d..", "/subscriptions/1/locks/a%2Fb%3Fc%23d.."},
		{"subscriptions/1%2F2", "n", "/subscriptions/1%252F2/locks/n"},
		{"subscriptions/1/../2", "n", ""},
		{"..", "n", ""},
		{"subscriptions/a..b", "n", ""},
		{"subscriptions/1?x=y", "n", ""},
		{"subscriptions/1#x", "n", ""},
		{"subscriptions//1", "n", ""},
		{"/", "n", ""},
		{"subscriptions/1", "..", ""},
		{"subscriptions/1", ".", ""},
		{"subscriptions/1", "", ""},
	} {
		got, err := BuildPath(template, map[string]string{"scope": c.scope, "name": c.name}, "scope")
		if got != c.want || (err == nil) != (c.want != "") {
			t.Errorf("%q and %q make %q, want %q (%v)", c.scope, c.name, got, c.want, err)
		}
	}
}
