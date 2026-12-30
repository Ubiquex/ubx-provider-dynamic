package circle

import (
	"slices"
	"testing"
)

const (
	byUser   = "the user has to"
	byAPI    = "only the API"
	byEither = "the user, or the API by itself"
)

func (a attribute) who() string {
	switch {
	case a.required && !a.optional && !a.computed:
		return byUser
	case a.computed && !a.required && !a.optional:
		return byAPI
	case a.computed && a.optional && !a.required:
		return byEither
	}
	return "nothing that is said here"
}

// who says of a few attributes who sets them. Most are in the elements of a
// list, where a plain type would have no place for that.
var who = map[string]map[string]string{
	"azure_network_virtualnetwork_virtual_network": {
		"properties.virtual_network_peerings.id":                                   byEither,
		"properties.virtual_network_peerings.etag":                                 byAPI,
		"properties.virtual_network_peerings.properties.resource_guid":             byAPI,
		"properties.virtual_network_peerings.properties.remote_virtual_network.id": byEither,
	},
	"azure_virtual_machine": {
		"properties.storage_profile.os_disk.managed_disk.id":    byEither,
		"properties.storage_profile.data_disks.lun":             byUser,
		"properties.storage_profile.data_disks.managed_disk.id": byEither,
	},
	"kubernetes_apps_deployment": {
		"spec.template.spec.containers.name":                 byUser,
		"spec.template.spec.containers.image_pull_policy":    byEither,
		"spec.template.spec.containers.ports.container_port": byUser,
		"spec.template.spec.containers.ports.protocol":       byEither,
	},
	"aws_app_config_experiment_definition": {
		"treatments.enabled":     byUser,
		"treatments.description": byEither,
		"treatments.key":         byAPI,
	},
}

// checkWho looks at what the provider answers to GetProviderSchema.
func checkWho(t *testing.T, s *Snapshot) {
	t.Helper()
	for name, paths := range who {
		all, ours := s.p.schemas[name]
		if !ours {
			continue
		}
		for at, want := range paths {
			var a attribute
			in := all.attributes
			for _, attr := range path(at) {
				i := slices.IndexFunc(in, func(a attribute) bool { return a.name == attr })
				if i < 0 {
					t.Errorf("%s has no %s: there is no %s", name, at, attr)
					a = attribute{}
					break
				}
				a = in[i]
				in = a.in
			}
			if a.name != "" && a.who() != want {
				t.Errorf("%s of %s is set by %q, and not by %q", at, name, a.who(), want)
			}
		}
	}
}
