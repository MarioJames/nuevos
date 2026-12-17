package public

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"testing"
)

func TestCheck(t *testing.T) {
	for _, a := range []string{"8.8.8.8:443", "1.1.1.1:80", "[2606:4700:4700::1111]:443", "10.1.2.3:8080"} {
		if err := check(a, parse("10.1.0.0/16")); err != nil {
			t.Errorf("%s: %v", a, err)
		}
	}
	for _, ip := range []string{
		"127.0.0.1", "10.0.0.1", "172.16.0.1", "192.168.1.1", "169.254.169.254", "100.64.0.1", "192.0.0.1",
		"198.18.0.1", "198.19.255.255", "0.0.0.0", "0.1.2.3", "224.0.0.1", "255.255.255.255", "192.0.2.1", "203.0.113.1",
		"::1", "::", "fc00::1", "fe80::1", "ff02::1", "::ffff:10.0.0.1", "::ffff:169.254.169.254", "64:ff9b::a00:1", "2002:a00:1::",
	} {
		if err := check(netip.AddrPortFrom(netip.MustParseAddr(ip), 443).String(), parse("10.1.0.0/16")); !errors.Is(err, ErrAddress) {
			t.Errorf("%s: %v", ip, err)
		}
	}
	if err := check("8.8.8.8:8443", nil); !errors.Is(err, ErrPort) {
		t.Error(err)
	}
}

// A harmless name that points to this machine, and a redirect to it.
func TestTransport(t *testing.T) {
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits++ }))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	first := httptest.NewServer(http.RedirectHandler("http://localhost:"+u.Port(), http.StatusFound))
	defer first.Close()
	for _, c := range []struct {
		url   string
		allow []netip.Prefix
	}{{"http://localhost:" + u.Port(), nil}, {first.URL, nil}} {
		if _, err := (&http.Client{Transport: Transport(c.allow)}).Get(c.url); !errors.Is(err, ErrAddress) {
			t.Errorf("%s: %v", c.url, err)
		}
	}
	if hits != 0 {
		t.Error("the server was reached")
	}
	if _, err := (&http.Client{Transport: Transport(parse("127.0.0.0/8", "::1/128"))}).Get(first.URL); err != nil || hits != 1 {
		t.Error(hits, err)
	}
}
