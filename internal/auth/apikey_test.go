package auth

import (
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
)

func TestAPIKeyHeader_Apply_SingleHeader(t *testing.T) {
	t.Setenv("UBX_TEST_TOKEN", "s3cr3t")
	a, err := Build("api_key_header", map[string]any{
		"headers": []map[string]any{
			{"name": "Authorization", "value_env": "UBX_TEST_TOKEN", "value_prefix": "Bearer "},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	req, _ := http.NewRequest(http.MethodGet, "https://example.invalid", nil)
	if err := a.Apply(req); err != nil {
		t.Fatal(err)
	}
	if got := req.Header.Get("Authorization"); got != "Bearer s3cr3t" {
		t.Fatalf("Authorization header = %q", got)
	}
}

func TestAPIKeyHeader_Apply_MultipleHeaders(t *testing.T) {
	t.Setenv("UBX_TEST_API_KEY", "apikey123")
	t.Setenv("UBX_TEST_APP_KEY", "appkey456")
	a, err := Build("api_key_header", map[string]any{
		"headers": []map[string]any{
			{"name": "DD-API-KEY", "value_env": "UBX_TEST_API_KEY"},
			{"name": "DD-APPLICATION-KEY", "value_env": "UBX_TEST_APP_KEY"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	req, _ := http.NewRequest(http.MethodGet, "https://example.invalid", nil)
	if err := a.Apply(req); err != nil {
		t.Fatal(err)
	}
	if got := req.Header.Get("DD-API-KEY"); got != "apikey123" {
		t.Fatalf("DD-API-KEY = %q", got)
	}
	if got := req.Header.Get("DD-APPLICATION-KEY"); got != "appkey456" {
		t.Fatalf("DD-APPLICATION-KEY = %q", got)
	}
}

func TestAPIKeyHeader_Apply_MissingEnvVar(t *testing.T) {
	os.Unsetenv("UBX_TEST_MISSING_TOKEN")
	a, err := Build("api_key_header", map[string]any{
		"headers": []map[string]any{{"name": "Authorization", "value_env": "UBX_TEST_MISSING_TOKEN"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	req, _ := http.NewRequest(http.MethodGet, "https://example.invalid", nil)
	if err := a.Apply(req); err == nil {
		t.Fatal("expected an error when the env var is unset")
	}
}

func TestAPIKeyHeader_Build_RejectsMissingFields(t *testing.T) {
	if _, err := Build("api_key_header", map[string]any{"headers": []map[string]any{}}); err == nil {
		t.Fatal("expected error for zero headers")
	}
	if _, err := Build("api_key_header", map[string]any{"headers": []map[string]any{{"value_env": "X"}}}); err == nil {
		t.Fatal("expected error for a header with no name")
	}
	if _, err := Build("api_key_header", map[string]any{"headers": []map[string]any{{"name": "X-Key"}}}); err == nil {
		t.Fatal("expected error for a header with no value_env (a literal value must never be accepted)")
	}
}

// TestAPIKeyHeader_RealHTTPServer proves the header actually lands on a
// real wire request (net/http/httptest, real TCP, not a mocked
// RoundTripper) -- hermetic, always runs.
func TestAPIKeyHeader_RealHTTPServer(t *testing.T) {
	t.Setenv("UBX_TEST_TOKEN", "wire-check")
	var seen string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = r.Header.Get("Authorization")
		w.WriteHeader(http.StatusOK)
	}))
	defer ts.Close()

	a, err := Build("api_key_header", map[string]any{
		"headers": []map[string]any{{"name": "Authorization", "value_env": "UBX_TEST_TOKEN", "value_prefix": "Bearer "}},
	})
	if err != nil {
		t.Fatal(err)
	}
	req, _ := http.NewRequest(http.MethodGet, ts.URL, nil)
	if err := a.Apply(req); err != nil {
		t.Fatal(err)
	}
	if _, err := http.DefaultClient.Do(req); err != nil {
		t.Fatal(err)
	}
	if seen != "Bearer wire-check" {
		t.Fatalf("server observed Authorization = %q", seen)
	}
}
