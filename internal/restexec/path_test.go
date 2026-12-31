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

// Google writes a method that isn't one of HTTP behind the thing.
func TestBuildPathWithAVerb(t *testing.T) {
	got, err := BuildPath("/v1/projects/{project}/secrets/{secret_id}:addVersion", map[string]string{"project": "p", "secret_id": "a:b/c"})
	if want := "/v1/projects/p/secrets/a:b%2Fc:addVersion"; got != want || err != nil {
		t.Errorf("got %q, want %q (%v)", got, want, err)
	}
	if got, err := BuildPath("/v1/secrets/{secret_id}:addVersion", nil); err == nil {
		t.Errorf("without the secret it is %q", got)
	}
}
