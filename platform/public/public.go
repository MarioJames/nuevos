// Package public fetches addresses that people and models name. It reaches the
// internet and not the network that the server stands in.
package public

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"os"
	"slices"
	"strings"
	"syscall"
	"time"
)

var (
	ErrAddress = errors.New("the address is not a public address")
	ErrPort    = errors.New("only the ports 80 and 443 can be used")
)

// special are the ranges that netip.Addr has no name for.
var special = parse(
	"0.0.0.0/8",       // this host on this network
	"100.64.0.0/10",   // carrier-grade NAT
	"192.0.0.0/24",    // IETF special purposes
	"192.0.2.0/24",    // documentation
	"198.18.0.0/15",   // benchmarking
	"198.51.100.0/24", // documentation
	"203.0.113.0/24",  // documentation
	"240.0.0.0/4",     // reserved, includes the broadcast address
	"::/96",           // the rest embed an IPv4 address or are for documentation
	"64:ff9b::/96",
	"64:ff9b:1::/48",
	"100::/64",
	"2001::/32",
	"2001:db8::/32",
	"2002::/16",
)

func parse(list ...string) (out []netip.Prefix) {
	for _, s := range list {
		out = append(out, netip.MustParsePrefix(s))
	}
	return out
}

// Networks reads NUEVOS_ALLOW_NETWORKS: networks that can be reached although
// they are not public, on every port. "10.1.0.0/16,192.168.7.5/32"
func Networks() (out []netip.Prefix, err error) {
	for s := range strings.SplitSeq(os.Getenv("NUEVOS_ALLOW_NETWORKS"), ",") {
		if s = strings.TrimSpace(s); s == "" {
			continue
		}
		p, err := netip.ParsePrefix(s)
		if err != nil {
			return nil, fmt.Errorf("NUEVOS_ALLOW_NETWORKS: %w", err)
		}
		out = append(out, p)
	}
	return out, nil
}

// Transport makes connections of one request or more. It checks the address that
// a name was resolved to right before it connects, also after a redirect.
func Transport(allow []netip.Prefix) *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.Proxy = nil // behind a proxy the check would see only the proxy
	t.DialContext = (&net.Dialer{Timeout: 10 * time.Second, Control: func(_, address string, _ syscall.RawConn) error {
		return check(address, allow)
	}}).DialContext
	return t
}

func check(address string, allow []netip.Prefix) error {
	a, err := netip.ParseAddrPort(address)
	if err != nil {
		return ErrAddress
	}
	ip := a.Addr().Unmap()
	in := func(p netip.Prefix) bool { return p.Contains(ip) }
	switch {
	case slices.ContainsFunc(allow, in):
		return nil
	case !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.Zone() != "" || slices.ContainsFunc(special, in):
		return fmt.Errorf("%w: %s", ErrAddress, ip)
	case a.Port() != 80 && a.Port() != 443:
		return fmt.Errorf("%w, not %d", ErrPort, a.Port())
	}
	return nil
}
