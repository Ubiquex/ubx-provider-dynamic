package circle

import (
	"slices"
	"strings"
	"testing"

	"github.com/ubiquex/ubx-provider-dynamic/internal/sensitive"
)

// secrets are some that people use, where most of the specs say nothing.
var secrets = map[string][]string{
	"kubernetes_core_secret": {"data", "string_data"},

	"aws_rds_dbinstance":                      {"master_user_password"},
	"aws_rds_dbcluster":                       {"master_user_password"},
	"aws_redshift_cluster":                    {"master_user_password"},
	"aws_secrets_manager_secret":              {"secret_string", "generate_secret_string.secret_string_template"},
	"aws_elasti_cache_replication_group":      {"auth_token"},
	"aws_iam_user":                            {"login_profile.password"},
	"azure_sql_server":                        {"properties.administrator_login_password"},
	"azure_db_for_postgresql_flexible_server": {"properties.administrator_login_password"},
	"azure_db_for_mysql_flexible_server":      {"properties.administrator_login_password"},
	"azure_compute_virtual_machine":           {"properties.os_profile.admin_password"},

	"google_sql_instance":                  {"root_password"},
	"google_sql_instance_user":             {"password"},
	"google_secret_manager_secret_version": {"payload.data"},
	"google_compute_ssl_certificate":       {"private_key", "self_managed.private_key"},

	"github_actions_secret":     {"encrypted_value"},
	"github_environment_secret": {"encrypted_value"},
	"github_dependabot_secret":  {"encrypted_value"},
	"github_codespaces_secret":  {"encrypted_value"},
	"github_repository_webhook": {"config.secret"},

	"digitalocean_database_cluster": {"connection.password", "connection.uri"},
	"digitalocean_database_user":    {"password"},

	"cloudflare_tunnel": {"tunnel_secret"},
	"datadog_api_key":   {"data.attributes.key"},
}

// at is the attribute at a path, or nil.
func (s schema) at(where string) *attribute {
	in := s.attributes
	var out *attribute
	for _, name := range strings.Split(where, ".") {
		i := slices.IndexFunc(in, func(a attribute) bool { return a.name == name })
		if i < 0 {
			return nil
		}
		out, in = &in[i], in[i].in
	}
	return out
}

// checkSecrets looks at what the provider calls sensitive. What the spec calls a secret
// is in the tally, read by the stand-in.
func checkSecrets(t *testing.T, s *Snapshot, got Tally) {
	t.Helper()
	named := func(at string) string { // the tally has the names of the API
		name, path, _ := strings.Cut(at, " ")
		return name + " " + strings.Join(snaked(strings.Split(path, ".")), ".")
	}
	plain := slices.Compact(slices.Sorted(slices.Values(got.Plain)))
	for _, l := range sensitive.List(s.name) {
		if l.Why == "" {
			continue
		}
		i := slices.IndexFunc(plain, func(at string) bool { return named(at) == l.Type+" "+l.Path })
		if i < 0 {
			t.Errorf("the spec has no mark for %s %s, so the line needs no reason", l.Type, l.Path)
			continue
		}
		plain = slices.Delete(plain, i, i+1)
	}
	for _, at := range plain {
		t.Errorf("the spec calls %s a secret, and the attribute isn't sensitive", at)
	}
	for name, paths := range secrets {
		if provider, _, _ := strings.Cut(name, "_"); provider != s.name {
			continue
		}
		is, ours := s.p.schemas[name]
		if !ours {
			t.Errorf("there is no %s", name)
			continue
		}
		for _, at := range paths {
			if a := is.at(at); a == nil {
				t.Errorf("%s has no %s", name, at)
			} else if !a.sensitive {
				t.Errorf("%s of %s isn't sensitive", at, name)
			}
		}
	}
	// A read sends what the ledger has, and it has no value of a secret. So the address
	// can't be made from one, and nothing could be read, changed or deleted.
	for name, ident := range s.snap.Identity {
		for _, attr := range ident {
			if a := s.p.schemas[name].at(attr); a != nil && a.sensitive {
				t.Errorf("%s is found by %s, and that is sensitive", name, attr)
			}
		}
	}
}
