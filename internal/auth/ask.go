package auth

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"golang.org/x/oauth2"

	"github.com/ubiquex/ubx-provider-dynamic/internal/hosts"
)

// machine is an address inside a machine or a container of a cloud, at which it
// finds its own login, such as 169.254.169.254. Nobody declares them, as nobody
// declares localhost: https://datatracker.ietf.org/doc/html/rfc3927 for those of
// all clouds, and fd00:ec2:: is the one of AWS.
func machine(host string) bool {
	if hosts.Local(host) {
		return true
	}
	ip, err := netip.ParseAddr(host)
	return err == nil && (ip.Is4() && ip.IsLinkLocalUnicast() || netip.MustParsePrefix("fd00:ec2::/32").Contains(ip))
}

// asks is what a login is asked for with. It goes to these hosts, if the provider
// declares them, and to addresses inside the machine. No answer can send it on,
// because what it sends is a login too.
func asks(may *hosts.Allowed, only ...string) (*http.Client, error) {
	to, err := hosts.Allow(only)
	if err != nil {
		return nil, err
	}
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.DialContext = (&net.Dialer{Timeout: 10 * time.Second}).DialContext
	may.Guard(t, machine)
	to.Guard(t, machine)
	return &http.Client{
		Transport:     &again{to: t},
		Timeout:       time.Minute,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}, nil
}

// again asks up to three times, if there is no answer or one that says that it is
// too much or broken for now. To ask for a login twice does nothing.
type again struct {
	to http.RoundTripper

	mu   sync.Mutex
	lost error
}

// lost is why the last request of a client had no answer, if it had none. The
// libraries of Azure and Google give only a text of that.
func lost(client *http.Client) error {
	a := client.Transport.(*again)
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.lost
}

func (a *again) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := a.tries(req)
	a.mu.Lock()
	defer a.mu.Unlock()
	a.lost = nil
	if err != nil {
		a.lost = &url.Error{Op: req.Method, URL: "https://" + req.URL.Host, Err: err}
	}
	return resp, err
}

func (a *again) tries(req *http.Request) (*http.Response, error) {
	for n := 1; ; n++ {
		resp, err := a.to.RoundTrip(req)
		if n == 3 || err == nil && resp.StatusCode < 500 && resp.StatusCode != http.StatusTooManyRequests ||
			errors.As(err, new(*hosts.Refused)) || req.Body != nil && req.GetBody == nil || machine(req.URL.Hostname()) {
			return resp, err
		}
		if resp != nil {
			resp.Body.Close()
		}
		select {
		case <-req.Context().Done():
			return nil, req.Context().Err()
		case <-time.After(time.Duration(n) * 300 * time.Millisecond):
		}
		req = req.Clone(req.Context())
		if req.GetBody != nil {
			if req.Body, err = req.GetBody(); err != nil {
				return nil, err
			}
		}
	}
}

// refused is that somebody who gives logins said no.
func refused(who string, status int, code string) *problem {
	text := fmt.Sprintf("%s says no, with HTTP %d", who, status)
	if word(code) {
		text += " and " + code
	}
	return &problem{text: text, later: status >= 500 || status == http.StatusTooManyRequests}
}

// word is that a code in an answer is one, and not something that has a login in it.
// The longest one that is known has 40 letters.
func word(code string) bool {
	return code != "" && len(code) <= 60 && !strings.ContainsFunc(code, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r == '_' || r == '.')
	})
}

// saysHTTP is what of an error of a request can be shown.
func saysHTTP(err error) (text string, later bool) {
	var there *hosts.Refused
	var no *oauth2.RetrieveError
	var op *net.OpError
	var dns *net.DNSError
	var none *url.Error
	who := ""
	if errors.As(err, &none) {
		if u, err := url.Parse(none.URL); err == nil {
			who = " from " + u.Host
		}
	}
	switch {
	case errors.As(err, &there):
		return there.Error(), false
	case errors.As(err, &no) && no.Response != nil:
		p := refused(no.Response.Request.URL.Host, no.Response.StatusCode, no.ErrorCode)
		return p.text, p.later
	case errors.As(err, &dns):
		return "there is no address for " + dns.Name, true
	case errors.As(err, &op) && op.Addr != nil:
		return "no connection to " + op.Addr.String(), true
	case errors.Is(err, context.DeadlineExceeded) || os.IsTimeout(err):
		return "there was no answer" + who + " in time", true
	case errors.Is(err, context.Canceled):
		return "the request was stopped", true
	case errors.As(err, new(*tls.CertificateVerificationError)):
		return "the certificate" + strings.Replace(who, " from ", " of ", 1) + " isn't one that this machine trusts", false
	case none != nil:
		return "the connection ended without an answer" + who, true
	}
	return "", false
}

// run starts a program that gives a login. It has the variables of the provider and
// no others, and more if somebody says so. What it writes on its other output isn't
// shown, because nobody knows what is in it. what is how the program is called for a
// person.
func run(ctx context.Context, what string, more []string, name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	var out bytes.Buffer
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = append(os.Environ(), more...)
	cmd.Stdout, cmd.Stderr = &out, io.Discard
	cmd.WaitDelay = time.Second
	var exit *exec.ExitError
	switch err := cmd.Run(); {
	case errors.Is(err, exec.ErrNotFound) || errors.Is(err, os.ErrNotExist):
		return nil, problemf("there is no program %s", name)
	case ctx.Err() != nil:
		return nil, &problem{text: fmt.Sprintf("%s didn't end within a minute", what), later: true}
	case errors.As(err, &exit):
		return nil, problemf("%s ended with %d. Run it yourself to see why", what, exit.ExitCode())
	case err != nil:
		return nil, problemf("%s can't be started", what)
	}
	if len(bytes.TrimSpace(out.Bytes())) == 0 {
		return nil, problemf("%s said nothing", what)
	}
	return out.Bytes(), nil
}
