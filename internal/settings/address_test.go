package settings

import "testing"

// Where a request goes, from the address in the spec and what a stack says.
func TestAddress(t *testing.T) {
	const (
		cloudControl = "https://cloudcontrolapi.us-east-1.amazonaws.com"
		id           = "0a1b2c3d-0000-4000-8000-000000000001"
	)
	tests := []struct {
		provider, spec string
		said           map[string]any
		want           string
	}{
		{"aws", cloudControl, map[string]any{"region": "eu-central-1"}, "https://cloudcontrolapi.eu-central-1.amazonaws.com"},
		{"aws", cloudControl, map[string]any{"region": "us-gov-west-1"}, "https://cloudcontrolapi.us-gov-west-1.amazonaws.com"},
		{"aws", cloudControl, map[string]any{"region": "cn-north-1"}, "https://cloudcontrolapi.cn-north-1.amazonaws.com.cn"},
		{"aws", cloudControl, map[string]any{"region": "eusc-de-east-1"}, "https://cloudcontrolapi.eusc-de-east-1.amazonaws.eu"},
		{"aws", "https://aws.example.invalid", map[string]any{"region": "eu-central-1"}, "https://aws.example.invalid"},
		{"datadog", "https://api.datadoghq.com", nil, "https://api.datadoghq.com"},
		{"datadog", "https://api.datadoghq.com", map[string]any{"site": "datadoghq.eu"}, "https://api.datadoghq.eu"},
		{"kubernetes", "https://kubernetes.example.invalid", map[string]any{"server": "https://10.0.0.1:6443"}, "https://10.0.0.1:6443"},
		{"kubernetes", "https://kubernetes.example.invalid", map[string]any{"server": "https://r.example.com/k8s/"}, "https://r.example.com/k8s"},
		{"github", "https://api.github.com", map[string]any{"owner": "o"}, "https://api.github.com"},
		{"github", "https://api.github.com", map[string]any{"owner": "o", "server": "github.com"}, "https://api.github.com"},
		{"github", "https://api.github.com", map[string]any{"owner": "o", "server": "https://github.example.com"}, "https://github.example.com/api/v3"},
		{"github", "https://api.github.com", map[string]any{"owner": "o", "server": "example.ghe.com"}, "https://api.example.ghe.com"},
		{"google", "https://storage.googleapis.com/storage/v1", map[string]any{"project": "p1"}, "https://storage.googleapis.com/storage/v1"},
		{"azure", "https://management.azure.com", map[string]any{"subscription_id": id}, "https://management.azure.com"},
	}
	for _, tt := range tests {
		v, err := Take(tt.provider, config(t, tt.provider, tt.said))
		if err != nil {
			t.Errorf("%s: %v", tt.provider, err)
			continue
		}
		template := Address(tt.provider, tt.spec)
		if again := Address(tt.provider, template); again != template {
			t.Errorf("%s: %s becomes %s the second time", tt.provider, template, again)
		}
		if got, err := v.Fill(template); got != tt.want || err != nil {
			t.Errorf("%s with %v: %s, %v. It has to be %s", tt.provider, tt.said, got, err, tt.want)
		}
	}
	// Before a stack has said anything there is no address, and the error says why.
	if got, err := New("aws").Values().Fill(Address("aws", cloudControl)); err == nil {
		t.Errorf("without a region the address is %s", got)
	}
	if got, err := New("datadog").Values().Fill("https://api.{site}"); got != "https://api.datadoghq.com" || err != nil {
		t.Errorf("without a site the address is %s, %v", got, err)
	}
}
