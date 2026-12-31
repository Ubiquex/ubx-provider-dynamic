package offline

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

var (
	ca    = &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "a test"}, NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	key   *ecdsa.PrivateKey
	caPEM []byte
	hosts = map[string]http.Handler{} // by host:port
)

// serve answers for every address: names on port 53, and what tests stand in for on
// 80 and 443.
func serve() error {
	var err error
	if key, err = ecdsa.GenerateKey(elliptic.P256(), rand.Reader); err != nil {
		return err
	}
	raw, err := x509.CreateCertificate(rand.Reader, ca, ca, &key.PublicKey, key)
	if err != nil {
		return err
	}
	caPEM = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: raw})
	udp, err := net.ListenPacket("udp4", "0.0.0.0:53")
	if err != nil {
		return err
	}
	go answerNames(udp)
	for _, port := range []string{"80", "443"} {
		l, err := net.Listen("tcp4", "0.0.0.0:"+port)
		if err != nil {
			return err
		}
		if port == "443" {
			l = tls.NewListener(l, &tls.Config{GetCertificate: func(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
				name := hello.ServerName
				if name == "" {
					name, _, _ = net.SplitHostPort(hello.Conn.LocalAddr().String())
				}
				mu.Lock()
				ok := may[name+":443"]
				mu.Unlock()
				if !ok {
					note(name + ":443")
				}
				return Certificate(name)
			}})
		}
		go (&http.Server{ErrorLog: log.New(io.Discard, "", 0), Handler: http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			host, _, err := net.SplitHostPort(req.Host)
			if err != nil {
				host = req.Host
			}
			mu.Lock()
			h := hosts[host+":"+port]
			mu.Unlock()
			if h == nil {
				note(host + ":" + port) // also if the connection is an old one
				http.Error(w, "nobody stands in for "+host, http.StatusMisdirectedRequest)
				return
			}
			h.ServeHTTP(w, req)
		})}).Serve(l)
	}
	return nil
}

// Certificate is one for a host that CA has signed.
func Certificate(host string) (*tls.Certificate, error) {
	leaf := &x509.Certificate{SerialNumber: big.NewInt(time.Now().UnixNano()), NotAfter: time.Now().Add(time.Hour), DNSNames: []string{host}}
	if ip := net.ParseIP(host); ip != nil {
		leaf.DNSNames, leaf.IPAddresses = nil, []net.IP{ip}
	}
	raw, err := x509.CreateCertificate(rand.Reader, leaf, ca, &key.PublicKey, key)
	return &tls.Certificate{Certificate: [][]byte{raw}, PrivateKey: key}, err
}

// CA is the certificate that has signed the ones of the stand-ins. The tests and what
// they start trust it, by SSL_CERT_FILE.
func CA() []byte { return caPEM }

// Serve stands in for a host at its real address until the test ends: at port 443
// with TLS, or at 80 if it is given as http://host. Two tests can't stand in for
// the same host at one time.
func Serve(t *testing.T, at string, h http.Handler) {
	t.Helper()
	Need(t)
	host, plain := strings.CutPrefix(at, "http://")
	port := "443"
	if plain {
		port = "80"
	}
	mu.Lock()
	defer mu.Unlock()
	if hosts[host+":"+port] != nil {
		t.Fatalf("another test stands in for %s now", at)
	}
	hosts[host+":"+port] = h
	may[host+":"+port], ever[host+":"+port] = true, true
	t.Cleanup(func() {
		mu.Lock()
		defer mu.Unlock()
		delete(hosts, host+":"+port)
		delete(may, host+":"+port)
	})
}

// answerNames gives each name that somebody stands in for an address of its own, and
// says of every other that there is none.
func answerNames(conn net.PacketConn) {
	buf := make([]byte, 1<<16)
	for {
		n, from, err := conn.ReadFrom(buf)
		if err != nil {
			return
		}
		var q dnsmessage.Message
		if q.Unpack(buf[:n]) != nil || len(q.Questions) == 0 {
			continue
		}
		name := strings.TrimSuffix(strings.ToLower(q.Questions[0].Name.String()), ".")
		a := dnsmessage.Message{Header: dnsmessage.Header{ID: q.ID, Response: true, RecursionAvailable: true}, Questions: q.Questions[:1]}
		if ip, ok := address(name); !ok {
			a.RCode = dnsmessage.RCodeNameError
			note("the name " + name)
		} else if q.Questions[0].Type == dnsmessage.TypeA {
			a.Answers = []dnsmessage.Resource{{Header: dnsmessage.ResourceHeader{Name: q.Questions[0].Name, Class: dnsmessage.ClassINET, TTL: 1}, Body: &dnsmessage.AResource{A: ip.As4()}}}
		}
		if raw, err := a.Pack(); err == nil {
			conn.WriteTo(raw, from)
		}
	}
}

func address(name string) (netip.Addr, bool) {
	mu.Lock()
	defer mu.Unlock()
	if !may[name+":443"] && !may[name+":80"] {
		return netip.Addr{}, false
	}
	for ip, n := range names {
		if n == name {
			return netip.MustParseAddr(ip), true
		}
	}
	ip := fmt.Sprintf("198.18.%d.%d", len(names)/250, len(names)%250+1)
	names[ip] = name
	return netip.MustParseAddr(ip), true
}
