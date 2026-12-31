package server

import (
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ubiquex/ubx-provider-dynamic/internal/auth"
	"github.com/ubiquex/ubx-provider-dynamic/internal/cloudformation/ccapi"
	"github.com/ubiquex/ubx-provider-dynamic/internal/hosts"
	"github.com/ubiquex/ubx-provider-dynamic/internal/offline"
)

func TestMain(m *testing.M) { offline.Main(m) }

// The role of a container is good for a second here, and AWS works for longer. Then
// AWS ends one before its time.
func TestTheLoginIsRenewedInALongWait(t *testing.T) {
	x := newService(t, serviceSchema)
	inner := x.s.CCAPI.Rest
	var mu sync.Mutex
	life, work := time.Second, 2500*time.Millisecond
	keys, late, creates := 0, 0, 0
	good := map[string]time.Time{}
	var begun time.Time

	t.Setenv("AWS_CONTAINER_CREDENTIALS_RELATIVE_URI", "/made-up")
	offline.Serve(t, "http://169.254.170.2", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		keys++
		id := fmt.Sprintf("ASIA%d", keys)
		good[id] = time.Now().Add(life)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"AccessKeyId": %q, "SecretAccessKey": "made-up", "Token": "made-up", "Expiration": %q}`, id, good[id].UTC().Format(time.RFC3339Nano))
	}))
	const at = "cloudcontrolapi.eu-central-1.amazonaws.com"
	credential := regexp.MustCompile(`Credential=(\w+)/`)
	offline.Serve(t, at, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if id := credential.FindStringSubmatch(r.Header.Get("Authorization")); id == nil || !time.Now().Before(good[id[1]]) {
			late++
			w.WriteHeader(400)
			io.WriteString(w, `{"__type": "com.amazon.coral.service#ExpiredTokenException", "message": "The security token included in the request is expired"}`)
			return
		}
		if strings.HasSuffix(r.Header.Get("X-Amz-Target"), ".CreateResource") {
			creates++
			begun = time.Now()
		}
		if strings.HasSuffix(r.Header.Get("X-Amz-Target"), ".GetResourceRequestStatus") && time.Since(begun) < work {
			io.WriteString(w, `{"ProgressEvent": {"OperationStatus": "IN_PROGRESS", "RequestToken": "a"}}`)
			return
		}
		// The stand-in of the other tests has the thing.
		req, err := http.NewRequest(r.Method, inner.BaseURL+"/", r.Body)
		if err != nil {
			t.Error(err)
			return
		}
		req.Header = r.Header.Clone()
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Error(err)
			return
		}
		defer resp.Body.Close()
		w.WriteHeader(resp.StatusCode)
		io.Copy(w, resp.Body)
	}))

	fresh := func() {
		a, err := auth.Build("aws", map[string]any{"service": "cloudcontrolapi"})
		if err != nil {
			t.Fatal(err)
		}
		if x.s.CCAPI.Rest.Hosts, err = hosts.Allow([]string{"*.amazonaws.com"}); err != nil {
			t.Fatal(err)
		}
		x.s.CCAPI.Rest.Authenticator = a
	}
	x.s.CCAPI = ccapi.NewClient("https://"+at, nil)
	x.s.PollInterval = 50 * time.Millisecond
	x.says("eu-central-1")
	fresh()
	x.must(nil, object{"name": "a"})
	if keys < 3 || late > 0 || creates != 1 {
		t.Errorf("%d keys, %d requests with an old one, %d creates", keys, late, creates)
	}

	life, work, keys = time.Hour, 300*time.Millisecond, 0
	fresh()
	if err := x.s.CCAPI.Rest.Ready(t.Context()); err == nil { // it has no region
		mu.Lock()
		clear(good)
		mu.Unlock()
	} else {
		t.Fatal(err)
	}
	x.must(nil, object{"name": "b"})
	if keys != 2 || late != 1 || creates != 2 {
		t.Errorf("%d keys, %d requests with an old one, %d creates", keys, late, creates)
	}
}
