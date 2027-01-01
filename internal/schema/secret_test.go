package schema

import (
	"slices"
	"strings"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
)

// A mark that means secret counts, wherever the spec has it. That something is
// write-only says nothing.
func TestSecret(t *testing.T) {
	thing := document(t, `{
	 "Key": {"type": "string", "x-ms-secret": true},
	 "Plain": {"type": "object", "required": ["kind"], "properties": {"kind": {"type": "string", "enum": ["Plain"]}, "login": {"type": "object", "properties": {"user": {"type": "string"}}}}},
	 "Own": {"type": "object", "required": ["kind"], "properties": {"kind": {"type": "string", "enum": ["Own"]}, "login": {"type": "object", "x-ms-secret": true, "properties": {"word": {"type": "string"}}}}},
	 "Thing": {"type": "object", "properties": {
	  "azure": {"type": "string", "x-ms-secret": true},
	  "cloudflare": {"type": "string", "x-sensitive": true},
	  "other": {"type": "string", "x-acme-sensitive": true},
	  "format": {"type": "string", "format": "password"},
	  "reference": {"$ref": "#/components/schemas/Key"},
	  "list": {"type": "array", "items": {"type": "string", "format": "password"}},
	  "map": {"type": "object", "additionalProperties": {"$ref": "#/components/schemas/Key"}},
	  "one": {"oneOf": [{"type": "string"}, {"$ref": "#/components/schemas/Key"}]},
	  "no_bucket": {"type": "string", "writeOnly": true},
	  "no_false": {"type": "string", "x-ms-secret": false},
	  "no_object": {"type": "object", "properties": {"in": {"$ref": "#/components/schemas/Key"}}}}}}`)
	for name, p := range thing["Thing"].Value.Properties {
		if want := !strings.HasPrefix(name, "no_"); Secret(p) != want {
			t.Errorf("%s: Secret is %v", name, !want)
		}
	}

	// A property joined from several kinds is a secret if it is one in one of them.
	refs := func(of ...string) (out openapi3.SchemaRefs) {
		for _, name := range of {
			out = append(out, thing[name].Value.Properties["login"])
		}
		return out
	}
	if p := join(refs("Plain", "Own")); !Secret(p) {
		t.Error("the login of both kinds is no secret")
	}
	if Secret(join(refs("Plain", "Plain"))) || Secret(thing["Plain"].Value.Properties["login"]) {
		t.Error("the login of the plain kind is a secret")
	}
}

func TestListed(t *testing.T) {
	all := document(t, `{"Yes": {"type": "string", "enum": ["a"]}, "Many": {"type": "array", "items": {"$ref": "#/components/schemas/Yes"}}, "No": {"type": "string"}, "Few": {"type": "array", "items": {"type": "string"}}}`)
	for name, want := range map[string]bool{"Yes": true, "Many": true, "No": false, "Few": false} {
		if Listed(all[name].Value) != want {
			t.Errorf("%s: Listed is %v", name, !want)
		}
	}
}

// No attribute can say of something in an open value that it is a secret.
func TestSecretInside(t *testing.T) {
	all := document(t, `{"Open": {"type": "object", "properties": {"userName": {"type": "string"}, "deep": {"type": "array", "items": {"oneOf": [{"type": "object", "properties": {"theWord": {"type": "string", "x-ms-secret": true}}}]}}, "again": {"$ref": "#/components/schemas/Open"}}}}`)
	var got []string
	SecretInside(all["Open"].Value, func(path []string, _ *openapi3.SchemaRef, marked bool) {
		at := strings.Join(path, ".")
		if marked {
			at += " secret"
		}
		got = append(got, at)
	})
	if want := []string{"again", "deep", "deep.the_word secret", "user_name"}; !slices.Equal(got, want) {
		t.Errorf("inside are %q, want %q", got, want)
	}
}

// These are the words of core/secretnames.go in ubiquex, and what it says of each.
func TestSoundsSecret(t *testing.T) {
	for _, name := range strings.Fields(`password admin_password passwords db_passwd passphrase pwd secret client_secret secret_string token auth_token tokens
	 access_key_id secret_id api_key apikey private_key private_key_pem ssh_key storage_key connection_string primary_connection_string credentials authorization
	 cookie password_base64 secret_json accessKey PrivateKey`) {
		if !SoundsSecret(name) {
			t.Errorf("%s doesn't sound like a secret", name)
		}
	}
	for _, name := range strings.Fields(`name key kms_key_id public_key key_name password_policy token_url token_id secret_arn secret_name secret_version token_ttl connection
	 partition_key password_length secret_region value data content keyboard compass`) {
		if SoundsSecret(name) {
			t.Errorf("%s sounds like a secret", name)
		}
	}
	// A word like value is as secret as what it is the value of.
	if !SoundsSecret("secret", "value") || !SoundsSecret("token", "data", "content") || SoundsSecret("label", "value") || SoundsSecret("secret", "label") {
		t.Error("the value of a secret is one, and that of a label is none")
	}
}
