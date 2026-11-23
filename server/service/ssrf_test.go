package service

import (
	"context"
	"net"
	"strings"
	"testing"
	"time"
)

func TestValidateHostSafetyWithAllowlist(t *testing.T) {
	t.Parallel()

	allowInternal := mustParseCIDRs([]string{"10.0.0.0/8", "192.168.1.0/24", "fd00::/8", "100.64.0.0/10"})
	allowAllDangerous := mustParseCIDRs([]string{"0.0.0.0/0", "::/0"})

	cases := []struct {
		name    string
		host    string
		allowed []*net.IPNet
		wantErr bool
	}{
		{name: "domain allowed offline without dns", host: "db.example.com", wantErr: false},
		{name: "internal domain allowed offline", host: "pg.internal.corp", wantErr: false},
		{name: "public ipv4 allowed", host: "93.184.216.34", wantErr: false},
		{name: "public ipv6 allowed", host: "2606:2800:220:1:248:1893:25c8:1946", wantErr: false},

		{name: "empty host rejected", host: "", wantErr: true},
		{name: "unix socket path rejected", host: "/var/run/postgresql", wantErr: true},
		{name: "backslash path rejected", host: `\\pipe\postgres`, wantErr: true},
		{name: "bracketed ipv6 rejected", host: "[::1]", wantErr: true},
		{name: "localhost rejected", host: "localhost", wantErr: true},
		{name: "localhost trailing dot rejected", host: "LOCALHOST.", wantErr: true},
		{name: "subdomain localhost rejected", host: "db.localhost", wantErr: true},

		{name: "loopback v4 rejected", host: "127.0.0.1", wantErr: true},
		{name: "loopback v4 high rejected", host: "127.255.255.254", wantErr: true},
		{name: "loopback v6 rejected", host: "::1", wantErr: true},
		{name: "v4 mapped loopback rejected", host: "::ffff:127.0.0.1", wantErr: true},
		{name: "link local metadata rejected", host: "169.254.169.254", wantErr: true},
		{name: "v4 mapped metadata rejected", host: "::ffff:169.254.169.254", wantErr: true},
		{name: "link local v6 rejected", host: "fe80::1", wantErr: true},
		{name: "link local v6 zoned rejected", host: "fe80::1%eth0", wantErr: true},
		{name: "unspecified v4 rejected", host: "0.0.0.0", wantErr: true},
		{name: "this network v4 rejected", host: "0.1.2.3", wantErr: true},
		{name: "unspecified v6 rejected", host: "::", wantErr: true},
		{name: "multicast v4 rejected", host: "224.0.0.1", wantErr: true},
		{name: "multicast v6 rejected", host: "ff02::1", wantErr: true},
		{name: "broadcast rejected", host: "255.255.255.255", wantErr: true},

		// Always-blocked ranges remain blocked even if SOURCE_ALLOWED_CIDRS is wide open.
		{name: "loopback still rejected with wildcard allowlist", host: "127.0.0.1", allowed: allowAllDangerous, wantErr: true},
		{name: "metadata still rejected with wildcard allowlist", host: "169.254.169.254", allowed: allowAllDangerous, wantErr: true},
		{name: "fe80 still rejected with wildcard allowlist", host: "fe80::1", allowed: allowAllDangerous, wantErr: true},
		{name: "unspecified still rejected with wildcard allowlist", host: "0.0.0.0", allowed: allowAllDangerous, wantErr: true},
		{name: "multicast still rejected with wildcard allowlist", host: "224.0.0.1", allowed: allowAllDangerous, wantErr: true},

		// RFC1918 / ULA / CGNAT: denied by default, allowed when configured.
		{name: "rfc1918 10/8 denied by default", host: "10.1.2.3", wantErr: true},
		{name: "rfc1918 172.16/12 denied by default", host: "172.16.5.4", wantErr: true},
		{name: "rfc1918 192.168/16 denied by default", host: "192.168.1.50", wantErr: true},
		{name: "ula denied by default", host: "fd12:3456::1", wantErr: true},
		{name: "cgnat denied by default", host: "100.64.0.5", wantErr: true},
		{name: "v4 mapped rfc1918 denied by default", host: "::ffff:10.0.0.5", wantErr: true},

		{name: "rfc1918 10/8 allowed when configured", host: "10.1.2.3", allowed: allowInternal, wantErr: false},
		{name: "rfc1918 192.168.1/24 allowed when configured", host: "192.168.1.50", allowed: allowInternal, wantErr: false},
		{name: "rfc1918 192.168.2/24 still denied if not in cidr", host: "192.168.2.50", allowed: allowInternal, wantErr: true},
		{name: "rfc1918 172.16/12 still denied if not in cidr", host: "172.16.5.4", allowed: allowInternal, wantErr: true},
		{name: "ula allowed when configured", host: "fd12:3456::1", allowed: allowInternal, wantErr: false},
		{name: "cgnat allowed when configured", host: "100.64.0.5", allowed: allowInternal, wantErr: false},
		{name: "v4 mapped rfc1918 allowed when v4 cidr configured", host: "::ffff:10.0.0.5", allowed: allowInternal, wantErr: false},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := validateHostSafetyWithAllowlist(tc.host, tc.allowed)
			if tc.wantErr && err == nil {
				t.Fatalf("expected error for host %q, got nil", tc.host)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("unexpected error for host %q: %v", tc.host, err)
			}
		})
	}
}

func TestSSRFControlFuncBlocksAndAllowsDialTargets(t *testing.T) {
	t.Parallel()

	allowInternal := mustParseCIDRs([]string{"10.0.0.0/8", "fd00::/8"})
	allowAllDangerous := mustParseCIDRs([]string{"0.0.0.0/0", "::/0"})

	cases := []struct {
		name    string
		network string
		address string
		allowed []*net.IPNet
		wantErr bool
	}{
		{name: "unix socket rejected", network: "unix", address: "/tmp/pg.sock", wantErr: true},
		{name: "udp rejected", network: "udp", address: "93.184.216.34:5432", wantErr: true},
		{name: "loopback rejected", network: "tcp4", address: "127.0.0.1:5432", allowed: allowAllDangerous, wantErr: true},
		{name: "metadata rejected", network: "tcp4", address: "169.254.169.254:80", allowed: allowAllDangerous, wantErr: true},
		{name: "fe80 rejected", network: "tcp6", address: "[fe80::1]:5432", allowed: allowAllDangerous, wantErr: true},
		{name: "v4 mapped loopback rejected", network: "tcp6", address: "[::ffff:127.0.0.1]:5432", allowed: allowAllDangerous, wantErr: true},
		{name: "private denied by default", network: "tcp4", address: "10.1.2.3:5432", wantErr: true},
		{name: "private allowed by cidr", network: "tcp4", address: "10.1.2.3:5432", allowed: allowInternal, wantErr: false},
		{name: "ula denied by default", network: "tcp6", address: "[fd00::1]:5432", wantErr: true},
		{name: "ula allowed by cidr", network: "tcp6", address: "[fd00::1]:5432", allowed: allowInternal, wantErr: false},
		{name: "public allowed", network: "tcp4", address: "93.184.216.34:5432", wantErr: false},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctrl := ssrfControlFunc(tc.allowed)
			err := ctrl(tc.network, tc.address, nil)
			if tc.wantErr && err == nil {
				t.Fatalf("expected control error for %s %s, got nil", tc.network, tc.address)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("unexpected control error for %s %s: %v", tc.network, tc.address, err)
			}
		})
	}
}

func TestSafeDialContextBlocksLoopbackBeforeConnect(t *testing.T) {
	t.Parallel()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen loopback: %v", err)
	}
	defer ln.Close()

	accepted := make(chan struct{}, 1)
	go func() {
		conn, err := ln.Accept()
		if err == nil {
			accepted <- struct{}{}
			_ = conn.Close()
		}
	}()

	dial := newSafeDialContext(time.Second, mustParseCIDRs([]string{"0.0.0.0/0"}))
	conn, err := dial(context.Background(), "tcp", ln.Addr().String())
	if err == nil {
		_ = conn.Close()
		t.Fatal("expected dial to loopback listener to be blocked")
	}
	if !strings.Contains(err.Error(), "not allowed") {
		t.Fatalf("unexpected dial error: %v", err)
	}
	select {
	case <-accepted:
		t.Fatal("dialer should block before completing TCP connection")
	case <-time.After(50 * time.Millisecond):
	}

	if _, err := dial(context.Background(), "unix", "/tmp/nonexistent.sock"); err == nil {
		t.Fatal("expected unix dial to be rejected")
	}
}
