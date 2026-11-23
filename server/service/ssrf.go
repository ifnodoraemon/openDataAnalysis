package service

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"strings"
	"syscall"
	"time"

	"github.com/ifnodoraemon/openDataAnalysis/config"
)

// alwaysBlockedCIDRs lists address ranges that must never be contacted by
// user-supplied datasource configurations, regardless of SOURCE_ALLOWED_CIDRS.
// This covers unspecified, loopback, link-local (including cloud metadata
// 169.254.169.254 and IPv6 fe80::/10), multicast, and reserved ranges.
var alwaysBlockedCIDRs []*net.IPNet

// defaultDeniedPrivateCIDRs lists private/internal ranges that are denied by
// default unless explicitly permitted by SOURCE_ALLOWED_CIDRS. RFC1918 and ULA
// are also checked via netip.Addr.IsPrivate().
var defaultDeniedPrivateCIDRs []*net.IPNet

func init() {
	alwaysBlockedCIDRs = mustParseCIDRs([]string{
		"0.0.0.0/8",
		"127.0.0.0/8",
		"169.254.0.0/16",
		"224.0.0.0/4",
		"240.0.0.0/4",
		"::/128",
		"::1/128",
		"fe80::/10",
		"ff00::/8",
		"100::/64",
	})
	defaultDeniedPrivateCIDRs = mustParseCIDRs([]string{
		"100.64.0.0/10",
		"192.0.0.0/24",
		"198.18.0.0/15",
	})
}

func mustParseCIDRs(cidrs []string) []*net.IPNet {
	out := make([]*net.IPNet, 0, len(cidrs))
	for _, cidr := range cidrs {
		_, network, err := net.ParseCIDR(cidr)
		if err != nil {
			panic("invalid CIDR: " + cidr)
		}
		out = append(out, network)
	}
	return out
}

func configuredSourceAllowedCIDRs() []*net.IPNet {
	if config.Cfg == nil {
		return nil
	}
	return config.Cfg.SourceAllowedCIDRs
}

// validateHostSafety performs offline validation on a configured datasource
// host: it rejects socket paths, localhost aliases, and unsafe literal IP
// addresses without performing DNS resolution (which happens at dial time via
// net.Dialer.Control to prevent DNS rebinding).
func validateHostSafety(host string) error {
	return validateHostSafetyWithAllowlist(host, configuredSourceAllowedCIDRs())
}

func validateHostSafetyWithAllowlist(host string, allowedCIDRs []*net.IPNet) error {
	trimmed := strings.TrimSpace(host)
	if trimmed == "" || trimmed != host {
		return fmt.Errorf("host is invalid")
	}
	if strings.ContainsAny(host, "/\\") {
		return fmt.Errorf("host must be a hostname or IP address")
	}
	if strings.HasPrefix(host, "[") || strings.HasSuffix(host, "]") {
		return fmt.Errorf("host must not include brackets")
	}

	normalizedHost := strings.ToLower(strings.TrimSuffix(host, "."))
	if normalizedHost == "localhost" || strings.HasSuffix(normalizedHost, ".localhost") {
		return fmt.Errorf("connection to localhost is not allowed")
	}

	if addr, err := netip.ParseAddr(host); err == nil {
		return checkAddrSafety(addr, allowedCIDRs)
	}
	return nil
}

func checkIPSafety(ip net.IP) error {
	return checkIPSafetyWithAllowlist(ip, configuredSourceAllowedCIDRs())
}

func checkIPSafetyWithAllowlist(ip net.IP, allowedCIDRs []*net.IPNet) error {
	if ip == nil {
		return fmt.Errorf("invalid IP address")
	}
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return fmt.Errorf("invalid IP address")
	}
	return checkAddrSafety(addr, allowedCIDRs)
}

func checkAddrSafety(addr netip.Addr, allowedCIDRs []*net.IPNet) error {
	if !addr.IsValid() {
		return fmt.Errorf("invalid IP address")
	}
	if addr.Zone() != "" {
		return fmt.Errorf("link-local zoned IP address is not allowed")
	}
	addr = addr.Unmap()

	if addr.IsLoopback() ||
		addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() ||
		addr.IsUnspecified() ||
		addr.IsMulticast() ||
		addr.IsInterfaceLocalMulticast() ||
		addrInCIDRs(addr, alwaysBlockedCIDRs) {
		return fmt.Errorf("connection to loopback, link-local, unspecified, or multicast network addresses is not allowed")
	}

	if addr.IsPrivate() || addrInCIDRs(addr, defaultDeniedPrivateCIDRs) {
		if addrInCIDRs(addr, allowedCIDRs) {
			return nil
		}
		return fmt.Errorf("connection to private/internal network addresses is not allowed")
	}
	return nil
}

func addrInCIDRs(addr netip.Addr, cidrs []*net.IPNet) bool {
	if len(cidrs) == 0 {
		return false
	}
	ip := net.IP(addr.AsSlice())
	for _, network := range cidrs {
		if network != nil && network.Contains(ip) {
			return true
		}
	}
	return false
}

func ssrfControlFunc(allowedCIDRs []*net.IPNet) func(network, address string, c syscall.RawConn) error {
	return func(network, address string, _ syscall.RawConn) error {
		switch network {
		case "tcp", "tcp4", "tcp6":
		default:
			return fmt.Errorf("network %q is not allowed for datasource connections", network)
		}
		host, _, err := net.SplitHostPort(address)
		if err != nil {
			return fmt.Errorf("invalid dial address %q: %w", address, err)
		}
		addr, err := netip.ParseAddr(host)
		if err != nil {
			return fmt.Errorf("unparseable dial IP %q: %w", host, err)
		}
		return checkAddrSafety(addr, allowedCIDRs)
	}
}

func newSafeDialContext(timeout time.Duration, allowedCIDRs []*net.IPNet) func(ctx context.Context, network, addr string) (net.Conn, error) {
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	dialer := &net.Dialer{
		Timeout: timeout,
		Control: ssrfControlFunc(allowedCIDRs),
	}
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		switch network {
		case "tcp", "tcp4", "tcp6":
		default:
			return nil, fmt.Errorf("network %q is not allowed for datasource connections", network)
		}
		return dialer.DialContext(ctx, network, addr)
	}
}
