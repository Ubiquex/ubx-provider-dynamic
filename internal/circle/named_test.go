package circle

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/ubiquex/ubx-provider-dynamic/internal/standin"
)

// one is what is tried with a type besides the circle: that what is written gets
// there, that what is taken out is gone, that what is fixed is refused with
// nothing sent, and that a secret makes no difference.
type one struct {
	write map[string]any // more than the smallest input, by the names of the API
	// labels is the path of the tags or labels, and out what is taken out later,
	// each with a dot between the names.
	labels string
	out    []string
	fixed  map[string]any
	secret string
	// change is what is changed, and id the attribute that only the API sets.
	change map[string]any
	id     string
}

// The passwords are made up.
var team = map[string]any{"team": "a", "costCenter": "7"}

var named = map[string]one{
	"azure_network_virtual_network": {
		write: map[string]any{"location": "westeurope", "tags": team, "properties": map[string]any{"flowTimeoutInMinutes": json.Number("10"), "addressSpace": map[string]any{"addressPrefixes": []any{"10.0.0.0/16"}},
			"virtualNetworkPeerings": []any{map[string]any{"id": "/one/peering", "name": "peering", "properties": map[string]any{"remoteVirtualNetwork": map[string]any{"id": "/another/network"}}}}}},
		labels: "tags", out: []string{"properties.flowTimeoutInMinutes", "tags"},
	},
	"azure_storage_account": {
		write:  map[string]any{"location": "westeurope", "tags": team, "properties": map[string]any{"minimumTlsVersion": "TLS1_2", "allowBlobPublicAccess": false}},
		labels: "tags", out: []string{"properties.minimumTlsVersion", "tags"},
	},
	"azure_compute_virtual_machine": {
		write: map[string]any{"location": "westeurope", "tags": team, "properties": map[string]any{"licenseType": "None", "hardwareProfile": map[string]any{"vmSize": "Standard_D2s_v3"},
			"storageProfile": map[string]any{"osDisk": map[string]any{"createOption": "Attach", "managedDisk": map[string]any{"id": "/one/disk"}}},
			"osProfile":      map[string]any{"computerName": "vm", "adminUsername": "someone", "adminPassword": "made-up-1"}}},
		labels: "tags", out: []string{"properties.licenseType", "tags"}, fixed: map[string]any{"location": "northeurope"}, secret: "properties.osProfile.adminPassword",
	},
	"azure_sql_server": {
		write:  map[string]any{"location": "westeurope", "tags": team, "properties": map[string]any{"version": "12.0", "administratorLogin": "someone", "administratorLoginPassword": "made-up-1"}},
		labels: "tags", out: []string{"properties.version", "tags"}, fixed: map[string]any{"location": "northeurope", "properties.administratorLogin": "another"}, secret: "properties.administratorLoginPassword",
	},
	"azure_db_for_postgresql_flexible_server": {
		write:  map[string]any{"location": "westeurope", "tags": team, "properties": map[string]any{"version": "17", "administratorLogin": "someone", "administratorLoginPassword": "made-up-1"}},
		labels: "tags", out: []string{"properties.version", "tags"}, fixed: map[string]any{"location": "northeurope", "properties.administratorLogin": "another"}, secret: "properties.administratorLoginPassword",
	},
	"kubernetes_apps_deployment": {
		write: map[string]any{"metadata": map[string]any{"name": "example", "labels": team, "annotations": map[string]any{"example.com/noteOne": "x"}},
			"spec": map[string]any{"replicas": json.Number("2"), "minReadySeconds": json.Number("5"), "selector": map[string]any{"matchLabels": map[string]any{"appName": "a"}},
				"template": map[string]any{"metadata": map[string]any{"labels": map[string]any{"appName": "a"}}, "spec": map[string]any{"containers": []any{map[string]any{"name": "a", "image": "example/a:1"}}}}}},
		labels: "metadata.labels", out: []string{"spec.minReadySeconds", "metadata.annotations"},
	},
	"kubernetes_core_config_map": {
		write:  map[string]any{"metadata": map[string]any{"name": "example", "labels": team}, "immutable": false, "data": map[string]any{"fileName": "x", "other_name": "y"}},
		labels: "metadata.labels", out: []string{"immutable", "data"},
	},
	"kubernetes_core_namespace": {
		write:  map[string]any{"metadata": map[string]any{"name": "example", "labels": team, "annotations": map[string]any{"example.com/noteOne": "x"}}, "spec": map[string]any{"finalizers": []any{"example.com/one"}}},
		labels: "metadata.labels", out: []string{"metadata.annotations", "spec.finalizers"},
	},
}

// These four came later.
func init() {
	n := func(v string) json.Number { return json.Number(v) }
	data := func(attributes map[string]any) map[string]any {
		return map[string]any{"data": map[string]any{"attributes": attributes}}
	}
	for name, what := range map[string]one{
		"github_repository": {
			write:  map[string]any{"description": "one", "private": true, "has_issues": true},
			change: map[string]any{"description": "two", "has_issues": false},
		},
		"github_label": {
			write:  map[string]any{"color": "ff0000", "description": "one"},
			change: map[string]any{"color": "00ff00"},
		},
		"github_repository_webhook": {
			write:  map[string]any{"active": true, "events": []any{"push"}, "config": map[string]any{"url": "https://example.com/one", "content_type": "json"}},
			change: map[string]any{"events": []any{"push", "issues"}, "active": false}, id: "hook_id",
		},
		"github_enterprise_ruleset": {
			write:  map[string]any{"name": "one", "target": "branch", "enforcement": "active", "rules": []any{map[string]any{"type": "deletion"}}},
			change: map[string]any{"name": "two", "enforcement": "disabled"}, id: "ruleset_id",
		},
		"datadog_monitor": {
			write:  map[string]any{"name": "cpu", "type": "metric alert", "query": "avg(last_5m):avg:system.cpu.user{*} > 90", "tags": []any{"team:a"}, "options": map[string]any{"thresholds": map[string]any{"critical": n("90")}}},
			change: map[string]any{"tags": []any{"team:b"}, "options.thresholds.critical": n("80")}, id: "monitor_id",
		},
		"datadog_dashboard": {
			write:  map[string]any{"title": "one", "layout_type": "ordered", "widgets": []any{map[string]any{"definition": map[string]any{"type": "note", "content": "x"}}}},
			change: map[string]any{"title": "two"}, id: "dashboard_id",
		},
		"datadog_role": {
			write: data(map[string]any{"name": "one"}), change: map[string]any{"data.attributes.name": "two"}, id: "role_id",
		},
		"cloudflare_zone": {
			write:  map[string]any{"name": "example.com", "account": map[string]any{"id": "023e105f4ecef8ad9ca31a8372d0c353"}, "type": "full"},
			change: map[string]any{"type": "partial"}, id: "zone_id",
		},
		"cloudflare_dns_record": {
			write:  map[string]any{"type": "A", "name": "www.example.com", "content": "192.0.2.1", "ttl": n("300"), "proxied": false},
			change: map[string]any{"content": "192.0.2.2", "proxied": true}, id: "dns_record_id",
		},
		// Nothing changes these three. What resizes a droplet is an action.
		"cloudflare_r2_bucket": {},
		"digitalocean_domain":  {},
		"digitalocean_droplet": {
			write: map[string]any{"name": "one", "region": "nyc3", "size": "s-1vcpu-1gb", "image": "ubuntu-24-04-x64", "tags": []any{"team:a"}}, id: "droplet_id",
		},
		"digitalocean_load_balancer": {
			write: map[string]any{"name": "one", "region": "nyc3", "forwarding_rules": []any{map[string]any{
				"entry_protocol": "http", "entry_port": n("80"), "target_protocol": "http", "target_port": n("80")}}},
			change: map[string]any{"name": "two", "size_unit": n("3")}, id: "lb_id",
		},
		"digitalocean_domain_record": {
			write:  map[string]any{"type": "A", "name": "www", "data": "192.0.2.1", "ttl": n("300")},
			change: map[string]any{"data": "192.0.2.2", "ttl": n("600")}, id: "domain_record_id",
		},
		"digitalocean_kubernetes_cluster": {
			write: map[string]any{"name": "one", "region": "fra1", "version": "1.33.1-do.0", "tags": []any{"team:a"},
				"node_pools": []any{map[string]any{"name": "a", "size": "s-1vcpu-2gb", "count": n("2")}}},
			change: map[string]any{"tags": []any{"team:b"}}, id: "cluster_id",
		},
	} {
		named[name] = what
	}
}

func path(at string) []string { return strings.Split(at, ".") }

func (what one) try(s *Snapshot, member string, def definition) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	api, name := s.apis[member], def.name
	api.Reset()
	api.Forgive, api.Login = nil, Said[s.name]["owner"]
	defer func() { api.Mask = nil }() // for the type after this one
	r := &round{ctx: ctx, p: s.p, api: api, def: def, schema: s.p.schemas[name]}
	in, err := api.Smallest(def.method, def.createPath, def.readAt)
	if err != nil {
		return err
	}
	in.Body = over(in.Body, what.write)
	if what.labels == "metadata.labels" {
		for p := range in.Path {
			if p == "name" {
				in.Path[p] = "example"
			}
		}
	}
	written, stopped := r.write(in)
	if stopped {
		return errors.New(r.out.Detail)
	}
	next, err := planned(r.schema, written)
	if err != nil {
		return err
	}
	null := tftypes.NewValue(r.schema.object, nil)

	if what.id != "" {
		set, err := with(next, path(what.id), "1")
		if err != nil {
			return err
		}
		if _, err := s.p.apply(ctx, name, null, set); err == nil || !strings.Contains(err.Error(), "adopt it") || len(api.Log()) > 0 {
			return fmt.Errorf("a create with %s sent %d requests and says: %v", what.id, len(api.Log()), err)
		}
	}

	// step applies the next state, reads it and checks what the API has.
	state := null
	step := func(want map[string]any) error {
		if state, err = s.p.apply(ctx, name, state, next); err != nil {
			return err
		}
		if state, err = s.p.read(ctx, name, state); err != nil {
			return err
		}
		if state.IsNull() {
			return errors.New("a read finds nothing")
		}
		for _, c := range leaves(want, nil) {
			if at := strings.Join(c.Path, "."); !r.has(state, c) || at != what.secret && !api.Shows(c) && !r.inside(c) {
				return fmt.Errorf("%s was to be %v, and it isn't", at, c.Value)
			}
		}
		return nil
	}
	if err := step(what.write); err != nil {
		return fmt.Errorf("the create: %w", err)
	}

	if what.id != "" {
		if v, _ := valueAt(state, path(what.id)); v.IsNull() || !v.IsKnown() {
			return fmt.Errorf("the state has no %s", what.id)
		}
	}
	if r.adopt(state) {
		return errors.New(r.out.Detail)
	}

	// The same program again, whatever the API shows for a secret.
	for _, api.Mask = range []any{nil, "", "****"} {
		again, err := s.p.read(ctx, name, state)
		if err != nil {
			return err
		}
		if !again.Equal(state) {
			return fmt.Errorf("a read makes a difference if the API shows %v for a secret", api.Mask)
		}
	}

	for at, v := range what.change {
		if next, err = with(state, path(at), v); err != nil {
			return err
		}
		if err := step(map[string]any{}); err != nil {
			return fmt.Errorf("the change of %s: %w", at, err)
		}
		if c := (standin.Change{Path: path(at), Value: v}); !r.has(state, c) || !api.Shows(c) {
			return fmt.Errorf("%s was changed to %v, and it isn't", at, v)
		}
	}

	// A label is changed, and one is taken away.
	if what.labels != "" {
		if next, err = with(state, path(what.labels), map[string]any{"team": "b"}); err != nil {
			return err
		}
		if err := step(map[string]any{}); err != nil {
			return fmt.Errorf("the change of the labels: %w", err)
		}
		seen, _ := json.Marshal(api.At(path(what.labels)))
		if string(seen) != `{"team":"b"}` {
			return fmt.Errorf("the API has the labels %s", seen)
		}
	}

	// What is taken out is gone, there and in the state.
	for _, out := range what.out {
		if next, err = with(state, path(out), nil); err != nil {
			return err
		}
		if err := step(map[string]any{}); err != nil {
			return fmt.Errorf("without %s: %w", out, err)
		}
		v := api.At(path(out))
		if all, ok := v.(map[string]any); ok && len(all) == 1 && all[standin.Applied] != nil {
			continue // that one is from kubectl, and stays
		}
		if v != nil {
			return fmt.Errorf("%s was taken out, and the API has %v", out, v)
		}
		if v, ok := valueAt(state, path(out)); ok && plain(v) != nil {
			return fmt.Errorf("%s was taken out, and the state has %v", out, plain(v))
		}
	}

	for at, v := range what.fixed {
		asked := len(api.Log())
		if next, err = with(state, path(at), v); err != nil {
			return err
		}
		if n, err := s.p.replaces(ctx, name, state, next); err != nil || n != 1 {
			return fmt.Errorf("a plan with another %s says that %d attributes are fixed: %v", at, n, err)
		}
		if _, err := s.p.apply(ctx, name, state, next); err == nil || !strings.Contains(err.Error(), "fixed at creation") || !strings.Contains(err.Error(), snake(at[strings.LastIndex(at, ".")+1:])) {
			return fmt.Errorf("a change of %s wasn't refused as fixed: %v", at, err)
		}
		if n := len(api.Log()) - asked; n > 0 {
			return fmt.Errorf("a change of %s was refused, and %d requests were sent", at, n)
		}
	}

	if what.secret != "" {
		if v, _ := valueAt(state, path(what.secret)); plain(v) != "made-up-1" {
			return fmt.Errorf("the state lost %s", what.secret)
		}
		// A new one is sent.
		if next, err = with(state, path(what.secret), "made-up-2"); err != nil {
			return err
		}
		if err := step(map[string]any{}); err != nil {
			return fmt.Errorf("with a new secret: %w", err)
		}
		if sent := lastWrite(api.Log()); !strings.Contains(sent.Body, "made-up-2") {
			return fmt.Errorf("a new secret wasn't sent: %s", sent)
		}
	}

	if _, err := s.p.apply(ctx, name, state, null); err != nil {
		return err
	}
	if state, err = s.p.read(ctx, name, state); err != nil || !state.IsNull() {
		return fmt.Errorf("it is still there after the delete: %v", err)
	}
	return nil
}

// inside is that the answer has an object with the value in it.
func (r *round) inside(c standin.Change) bool {
	answer, place := r.api.Seen()
	in, ok := under(under(answer, place), c.Path).(map[string]any)
	return ok && shows(in, c.Value)
}

// over is a body with more in it.
func over(body, more map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range body {
		out[k] = v
	}
	for k, v := range more {
		a, _ := out[k].(map[string]any)
		if b, ok := v.(map[string]any); ok && a != nil {
			v = over(a, b)
		}
		out[k] = v
	}
	return out
}
