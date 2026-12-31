package circle

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/ubiquex/ubx-provider-dynamic/internal/published"
)

// logbook is a stderr that can be read while it is written.
type logbook struct {
	mu   sync.Mutex
	text bytes.Buffer
}

func (l *logbook) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.text.Write(p)
}

func (l *logbook) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.text.String()
}

// Every part of the login has "hush-hush" in it. The API works, or it refuses each
// request, or who gives the login does, and they say all that they got. Then the
// errors, the state and the log of the provider have none of it.
func TestPlaceSaysNothingOfALogin(t *testing.T) {
	binary := placed(t)
	quiet := strings.NewReplacer("made-up", "hush-hush", "MADEUP", "HUSHHUSH")
	t.Run("all", func(t *testing.T) {
		for _, one := range published.All() {
			for _, how := range []string{"works", "the API refuses", "no login"} {
				if how == "no login" && len(places[one.Name].asks) == 0 {
					continue // nobody is asked for it
				}
				t.Run(one.Name+", "+how, func(t *testing.T) {
					t.Parallel()
					x := openPlace(t, one.Name)
					env := map[string]string{}
					for name, v := range x.env {
						env[name] = quiet.Replace(v)
					}
					x.env = env
					for file, text := range x.files {
						if err := os.WriteFile(filepath.Join(x.dir, file), []byte(quiet.Replace(text)), 0o600); err != nil {
							t.Fatal(err)
						}
					}
					var log logbook
					x.log = &log
					inner, sent := x.net.answer, 0
					x.net.answer = http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
						gives := false
						for _, host := range x.asks {
							gives = gives || req.URL.Host == host
						}
						if how == "works" || how == "the API refuses" && gives || strings.HasSuffix(req.URL.Path, "/openid-configuration") {
							rec := httptest.NewRecorder()
							inner.ServeHTTP(rec, req)
							for name, v := range rec.Header() {
								w.Header()[name] = v
							}
							w.WriteHeader(rec.Code)
							text := rec.Body.String()
							if gives { // the API has other things that are made up
								text = quiet.Replace(text)
							}
							io.WriteString(w, text)
							return
						}
						var all bytes.Buffer
						all.WriteString(req.Method + " " + req.URL.String() + "\n")
						_ = req.Header.Write(&all)
						_, _ = io.Copy(&all, req.Body)
						if strings.Contains(strings.ToLower(all.String()), "hushhush") || strings.Contains(all.String(), "hush-hush") {
							sent++
						}
						w.Header().Set("Content-Type", "application/json")
						w.WriteHeader(http.StatusForbidden)
						_ = json.NewEncoder(w).Encode(map[string]any{"message": all.String(), "error": all.String(), "errors": []any{map[string]string{"message": all.String()}}, "__type": all.String()})
					})
					r, stop := x.start(t, binary, Said[one.Name])
					var out []string
					state, err := r.create(false)
					if (err == nil) != (how == "works") {
						t.Errorf("a create says %v", err)
					}
					if err != nil {
						out = append(out, err.Error())
						written, _ := r.write(r.in)
						if state, err = planned(r.schema, written); err != nil {
							t.Fatal(err)
						}
					}
					out = append(out, state.String())
					again, err := r.p.read(r.ctx, x.typeName, state)
					if (err == nil) != (how == "works") {
						t.Errorf("a read says %v", err)
					}
					if err != nil {
						out = append(out, err.Error())
					} else {
						out = append(out, again.String())
					}
					nothing := tftypes.NewValue(r.schema.object, nil)
					after, err := r.p.apply(r.ctx, x.typeName, state, nothing)
					if (err == nil) != (how == "works") {
						t.Errorf("a delete says %v", err)
					}
					if err != nil {
						out = append(out, err.Error())
					}
					out = append(out, after.String())
					stop()
					if how != "works" && sent == 0 {
						t.Error("no answer had the login in it")
					}
					out = append(out, log.String())
					for _, text := range out {
						if low := strings.ToLower(text); strings.Contains(low, "hush-hush") || strings.Contains(low, "hushhush") {
							t.Errorf("it says %.600s", text)
						}
					}
					t.Logf("%d bytes were logged. %.300s", len(log.String()), out[0])
				})
			}
		}
	})
}
