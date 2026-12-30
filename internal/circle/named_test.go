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
	// forgive is what is only done by the second part of UBI-401.
	forgive []standin.Reason
}

// The passwords are made up.
var (
	inAzure = []standin.Reason{standin.Waiting, standin.NoAnswer}
	inKube  = []standin.Reason{standin.Media}
	team    = map[string]any{"team": "a", "costCenter": "7"}
)

var named = map[string]one{
	"azure_network_virtualnetwork_virtual_network": {
		write:  map[string]any{"location": "westeurope", "tags": team, "properties": map[string]any{"flowTimeoutInMinutes": json.Number("10"), "addressSpace": map[string]any{"addressPrefixes": []any{"10.0.0.0/16"}}}},
		labels: "tags", out: []string{"properties.flowTimeoutInMinutes", "tags"}, forgive: inAzure,
	},
	"azure_storage_openapi_storage_account": {
		write:  map[string]any{"location": "westeurope", "tags": team, "properties": map[string]any{"minimumTlsVersion": "TLS1_2", "allowBlobPublicAccess": false}},
		labels: "tags", out: []string{"properties.minimumTlsVersion", "tags"}, forgive: inAzure,
	},
	"azure_virtual_machine": {
		write: map[string]any{"location": "westeurope", "tags": team, "properties": map[string]any{"licenseType": "None", "hardwareProfile": map[string]any{"vmSize": "Standard_D2s_v3"},
			"osProfile": map[string]any{"computerName": "vm", "adminUsername": "someone", "adminPassword": "made-up-1"}}},
		labels: "tags", out: []string{"properties.licenseType", "tags"}, fixed: map[string]any{"location": "northeurope"}, secret: "properties.osProfile.adminPassword", forgive: inAzure,
	},
	"azure_sql_servers_server": {
		write:  map[string]any{"location": "westeurope", "tags": team, "properties": map[string]any{"version": "12.0", "administratorLogin": "someone", "administratorLoginPassword": "made-up-1"}},
		labels: "tags", out: []string{"properties.version", "tags"}, fixed: map[string]any{"location": "northeurope", "properties.administratorLogin": "another"}, secret: "properties.administratorLoginPassword", forgive: inAzure,
	},
	"azure_postgresql_openapi_server": {
		write:  map[string]any{"location": "westeurope", "tags": team, "properties": map[string]any{"version": "17", "administratorLogin": "someone", "administratorLoginPassword": "made-up-1"}},
		labels: "tags", out: []string{"properties.version", "tags"}, fixed: map[string]any{"location": "northeurope", "properties.administratorLogin": "another"}, secret: "properties.administratorLoginPassword", forgive: inAzure,
	},
	"kubernetes_apps_deployment": {
		write: map[string]any{"metadata": map[string]any{"name": "example", "labels": team, "annotations": map[string]any{"example.com/noteOne": "x"}},
			"spec": map[string]any{"replicas": json.Number("2"), "minReadySeconds": json.Number("5"), "selector": map[string]any{"matchLabels": map[string]any{"appName": "a"}},
				"template": map[string]any{"metadata": map[string]any{"labels": map[string]any{"appName": "a"}}, "spec": map[string]any{"containers": []any{map[string]any{"name": "a", "image": "example/a:1"}}}}}},
		labels: "metadata.labels", out: []string{"spec.minReadySeconds", "metadata.annotations"}, forgive: inKube,
	},
	"kubernetes_core_config_map": {
		write:  map[string]any{"metadata": map[string]any{"name": "example", "labels": team}, "immutable": false, "data": map[string]any{"fileName": "x", "other_name": "y"}},
		labels: "metadata.labels", out: []string{"immutable", "data"}, forgive: inKube,
	},
	"kubernetes_core_namespace": {
		write:  map[string]any{"metadata": map[string]any{"name": "example", "labels": team, "annotations": map[string]any{"example.com/noteOne": "x"}}, "spec": map[string]any{"finalizers": []any{"example.com/one"}}},
		labels: "metadata.labels", out: []string{"metadata.annotations", "spec.finalizers"}, forgive: inKube,
	},
}

func path(at string) []string { return strings.Split(at, ".") }

func (what one) try(s *Snapshot, member string, def definition) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	api, name := s.apis[member], def.name
	api.Reset()
	api.Forgive = map[standin.Reason]bool{}
	for _, r := range what.forgive {
		api.Forgive[r] = true
	}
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
			if at := strings.Join(c.Path, "."); !r.has(state, c) || at != what.secret && !api.Shows(c) {
				return fmt.Errorf("%s was to be %v, and it isn't", at, c.Value)
			}
		}
		return nil
	}
	if err := step(what.write); err != nil {
		return fmt.Errorf("the create: %w", err)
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

	// A label is changed, and one is taken away.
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

	// What is taken out is gone, there and in the state.
	for _, out := range what.out {
		if next, err = with(state, path(out), nil); err != nil {
			return err
		}
		if err := step(map[string]any{}); err != nil {
			return fmt.Errorf("without %s: %w", out, err)
		}
		if v := api.At(path(out)); v != nil {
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
		log := api.Log()
		if sent := log[len(log)-2]; !strings.Contains(sent.Body, "made-up-2") {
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
