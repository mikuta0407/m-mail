// Package netguard prevents outbound IMAP/SMTP connections to internal
// addresses (SSRF). Account settings are user-supplied, so without a guard a
// user could make the server connect to loopback services, the LAN, or a
// cloud metadata endpoint (169.254.169.254).
package netguard

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"sync/atomic"
	"syscall"
	"time"
)

// blockPrivate is false by default (= private addresses allowed) so that
// code paths which never call Configure, e.g. tests against loopback
// servers, keep working. main calls Configure(false) in production.
var blockPrivate atomic.Bool

// ErrForbiddenAddress is returned (wrapped) when a dial targets a blocked address.
var ErrForbiddenAddress = errors.New("netguard: connection to private or reserved address is not allowed")

// Configure sets whether connections to loopback, private, link-local and
// other non-public addresses are permitted.
func Configure(allowPrivate bool) {
	blockPrivate.Store(!allowPrivate)
}

// Control is a net.Dialer Control function that rejects connections to
// non-public addresses unless allowed by Configure. It runs for every
// address actually dialed (after DNS resolution), so a hostname resolving to
// an internal IP, including via DNS rebinding, is rejected too.
func Control(_, address string, _ syscall.RawConn) error {
	if !blockPrivate.Load() {
		return nil
	}
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return fmt.Errorf("%w: %s", ErrForbiddenAddress, address)
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return fmt.Errorf("%w: %s", ErrForbiddenAddress, address)
	}
	if !IsPublic(ip) {
		return fmt.Errorf("%w: %s", ErrForbiddenAddress, ip)
	}
	return nil
}

// Dialer returns a net.Dialer with Control set and the given timeout.
func Dialer(timeout time.Duration) *net.Dialer {
	return &net.Dialer{Timeout: timeout, Control: Control}
}

// IsPublic reports whether ip is a globally routable unicast address.
func IsPublic(ip netip.Addr) bool {
	ip = ip.Unmap()
	switch {
	case !ip.IsValid(),
		ip.IsUnspecified(),
		ip.IsLoopback(),
		ip.IsPrivate(),          // 10/8, 172.16/12, 192.168/16, fc00::/7
		ip.IsLinkLocalUnicast(), // 169.254/16 (incl. metadata), fe80::/10
		ip.IsMulticast():
		return false
	}
	for _, p := range reserved {
		if p.Contains(ip) {
			return false
		}
	}
	return true
}

// reserved lists further non-public ranges not covered by the netip helpers.
var reserved = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),      // "this network"
	netip.MustParsePrefix("100.64.0.0/10"),  // carrier-grade NAT
	netip.MustParsePrefix("192.0.0.0/24"),   // IETF protocol assignments
	netip.MustParsePrefix("198.18.0.0/15"),  // benchmarking
	netip.MustParsePrefix("240.0.0.0/4"),    // reserved, incl. broadcast
	netip.MustParsePrefix("64:ff9b:1::/48"), // local-use NAT64
	netip.MustParsePrefix("fec0::/10"),      // deprecated site-local
}
