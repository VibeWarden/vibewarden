package egress_test

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	egressadapter "github.com/vibewarden/vibewarden/internal/adapters/egress"
)

// TestNewSSRFGuard_InvalidAllowedPrivate verifies that malformed CIDRs in
// AllowedPrivate are rejected at construction time.
func TestNewSSRFGuard_InvalidAllowedPrivate(t *testing.T) {
	t.Parallel()

	_, err := egressadapter.NewSSRFGuard(egressadapter.SSRFGuardConfig{
		BlockPrivate:   true,
		AllowedPrivate: []string{"not-a-cidr"},
	})
	if err == nil {
		t.Fatal("NewSSRFGuard should have returned an error for malformed CIDR")
	}
}

// TestNewSSRFGuard_ValidAllowedPrivate verifies that valid CIDRs are accepted.
func TestNewSSRFGuard_ValidAllowedPrivate(t *testing.T) {
	t.Parallel()

	_, err := egressadapter.NewSSRFGuard(egressadapter.SSRFGuardConfig{
		BlockPrivate:   true,
		AllowedPrivate: []string{"192.168.1.0/24", "10.0.0.0/8"},
	})
	if err != nil {
		t.Fatalf("NewSSRFGuard returned unexpected error: %v", err)
	}
}

// TestSSRFGuard_IsBlocked_IPLiteral exercises the SSRF verdict for IP-literal
// addresses, bypassing DNS resolution.
//
// It asserts via CheckAddr rather than DialContext on purpose: the two
// "not blocked" cases used to let DialContext open a real TCP connection to a
// public IP, which hangs for the full OS connect timeout on a runner with no
// egress (75s locally, ~270s on a hosted runner) and single-handedly set the
// wall-clock of the CI test step (#1313). CheckAddr is the same verdict with
// no network. The dial path itself stays covered by
// TestSSRFGuard_DialContext_AllowedPrivate and TestSSRFGuard_BlockPrivateFalse.
func TestSSRFGuard_IsBlocked_IPLiteral(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		addr        string
		allowedCIDR []string
		wantBlocked bool
	}{
		{
			name:        "loopback 127.0.0.1 is blocked",
			addr:        "127.0.0.1:80",
			wantBlocked: true,
		},
		{
			name:        "RFC 1918 10.x is blocked",
			addr:        "10.0.0.1:80",
			wantBlocked: true,
		},
		{
			name:        "RFC 1918 172.16.x is blocked",
			addr:        "172.16.0.1:80",
			wantBlocked: true,
		},
		{
			name:        "RFC 1918 192.168.x is blocked",
			addr:        "192.168.1.100:80",
			wantBlocked: true,
		},
		{
			name:        "link-local 169.254.x is blocked",
			addr:        "169.254.1.1:80",
			wantBlocked: true,
		},
		{
			name:        "IPv6 loopback ::1 is blocked",
			addr:        "[::1]:80",
			wantBlocked: true,
		},
		{
			name:        "IPv6 link-local fe80:: is blocked",
			addr:        "[fe80::1]:80",
			wantBlocked: true,
		},
		{
			name:        "IPv6 unique local fc00:: is blocked",
			addr:        "[fc00::1]:80",
			wantBlocked: true,
		},
		{
			name:        "public IP is not blocked",
			addr:        "1.1.1.1:80",
			wantBlocked: false,
		},
		{
			name:        "public IP 8.8.8.8 is not blocked",
			addr:        "8.8.8.8:80",
			wantBlocked: false,
		},
		{
			name:        "192.168.1.1 blocked but exempted by allowed_private",
			addr:        "192.168.1.1:80",
			allowedCIDR: []string{"192.168.1.0/24"},
			wantBlocked: false,
		},
		{
			name:        "10.0.0.1 blocked and not in allowed_private",
			addr:        "10.0.0.1:80",
			allowedCIDR: []string{"192.168.1.0/24"},
			wantBlocked: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			guard, err := egressadapter.NewSSRFGuard(egressadapter.SSRFGuardConfig{
				BlockPrivate:   true,
				AllowedPrivate: tt.allowedCIDR,
			})
			if err != nil {
				t.Fatalf("NewSSRFGuard: %v", err)
			}

			checkErr := guard.CheckAddr(context.Background(), tt.addr)
			gotBlocked := isSSRFBlocked(checkErr)

			if gotBlocked != tt.wantBlocked {
				t.Errorf("CheckAddr(%q): blocked=%v, want blocked=%v (err=%v)",
					tt.addr, gotBlocked, tt.wantBlocked, checkErr)
			}
		})
	}
}

// TestSSRFGuard_DialContext_AllowedPrivate covers the full DialContext path —
// verdict plus a real dial — without leaving the loopback interface: the guard
// exempts 127.0.0.0/8, so the connection to a local listener is allowed and
// completes immediately.
func TestSSRFGuard_DialContext_AllowedPrivate(t *testing.T) {
	t.Parallel()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen: %v", err)
	}
	defer ln.Close() //nolint:errcheck

	guard, err := egressadapter.NewSSRFGuard(egressadapter.SSRFGuardConfig{
		BlockPrivate:   true,
		AllowedPrivate: []string{"127.0.0.0/8"},
	})
	if err != nil {
		t.Fatalf("NewSSRFGuard: %v", err)
	}

	conn, err := guard.DialContext(context.Background(), "tcp", ln.Addr().String())
	if err != nil {
		t.Fatalf("DialContext(%q): unexpected error: %v", ln.Addr(), err)
	}
	if err := conn.Close(); err != nil {
		t.Errorf("closing connection: %v", err)
	}
}

// TestSSRFGuard_DialContext_BlockedNeverDials verifies that a blocked address
// is rejected by DialContext itself, not by the dialer underneath it.
func TestSSRFGuard_DialContext_BlockedNeverDials(t *testing.T) {
	t.Parallel()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen: %v", err)
	}
	defer ln.Close() //nolint:errcheck

	guard, err := egressadapter.NewSSRFGuard(egressadapter.SSRFGuardConfig{
		BlockPrivate: true,
	})
	if err != nil {
		t.Fatalf("NewSSRFGuard: %v", err)
	}

	conn, dialErr := guard.DialContext(context.Background(), "tcp", ln.Addr().String())
	if conn != nil {
		conn.Close() //nolint:errcheck
		t.Fatalf("DialContext(%q) returned a connection to a blocked address", ln.Addr())
	}
	if !isSSRFBlocked(dialErr) {
		t.Errorf("DialContext(%q): got %v, want *SSRFBlockedError", ln.Addr(), dialErr)
	}
}

// TestSSRFGuard_InvalidAddr verifies that a malformed host:port is reported as
// a parse failure and not as an SSRF block.
func TestSSRFGuard_InvalidAddr(t *testing.T) {
	t.Parallel()

	guard, err := egressadapter.NewSSRFGuard(egressadapter.SSRFGuardConfig{
		BlockPrivate: true,
	})
	if err != nil {
		t.Fatalf("NewSSRFGuard: %v", err)
	}

	checkErr := guard.CheckAddr(context.Background(), "no-port-here")
	if checkErr == nil {
		t.Fatal("CheckAddr(\"no-port-here\"): expected an error")
	}
	if isSSRFBlocked(checkErr) {
		t.Errorf("CheckAddr(\"no-port-here\") = %v, want a parse error not an SSRF block", checkErr)
	}
}

// TestSSRFGuard_BlockPrivateFalse verifies that when BlockPrivate is false,
// private IPs are allowed through without checking.
func TestSSRFGuard_BlockPrivateFalse(t *testing.T) {
	t.Parallel()

	guard, err := egressadapter.NewSSRFGuard(egressadapter.SSRFGuardConfig{
		BlockPrivate: false,
	})
	if err != nil {
		t.Fatalf("NewSSRFGuard: %v", err)
	}

	// When BlockPrivate is false, the guard should not reject private IPs.
	// We can't actually dial loopback in a unit test reliably, but we can check
	// that the error returned is NOT an SSRFBlockedError (it may be a connection
	// refused error or similar).
	_, dialErr := guard.DialContext(context.Background(), "tcp", "127.0.0.1:1")
	if isSSRFBlocked(dialErr) {
		t.Error("DialContext should not return SSRFBlockedError when BlockPrivate is false")
	}
}

// TestSSRFGuard_PublicAddr verifies that a well-known public address passes the
// guard. It asks for the verdict only — dialing 1.1.1.1 for real made this test
// depend on the runner having egress (#1313).
func TestSSRFGuard_PublicAddr(t *testing.T) {
	t.Parallel()

	guard, err := egressadapter.NewSSRFGuard(egressadapter.SSRFGuardConfig{
		BlockPrivate: true,
	})
	if err != nil {
		t.Fatalf("NewSSRFGuard: %v", err)
	}

	if err := guard.CheckAddr(context.Background(), "1.1.1.1:443"); err != nil {
		t.Errorf("CheckAddr(1.1.1.1:443): public address should not be blocked, got: %v", err)
	}
}

// TestSSRFBlockedError_Error verifies the error message format.
func TestSSRFBlockedError_Error(t *testing.T) {
	t.Parallel()

	e := &egressadapter.SSRFBlockedError{
		Host: "internal.corp.example",
		IP:   net.ParseIP("10.0.0.1"),
	}
	msg := e.Error()
	if msg == "" {
		t.Error("SSRFBlockedError.Error() returned empty string")
	}
	for _, want := range []string{"SSRF", "internal.corp.example", "10.0.0.1"} {
		if !contains(msg, want) {
			t.Errorf("SSRFBlockedError.Error() = %q, does not contain %q", msg, want)
		}
	}
}

// TestSSRFGuard_Multicast verifies that multicast addresses are blocked.
func TestSSRFGuard_Multicast(t *testing.T) {
	t.Parallel()

	guard, err := egressadapter.NewSSRFGuard(egressadapter.SSRFGuardConfig{
		BlockPrivate: true,
	})
	if err != nil {
		t.Fatalf("NewSSRFGuard: %v", err)
	}

	multicastAddrs := []string{
		"224.0.0.1:80", // IPv4 multicast
		"239.0.0.1:80", // IPv4 multicast (admin-scoped)
		"[ff02::1]:80", // IPv6 multicast
	}
	for _, addr := range multicastAddrs {
		t.Run(addr, func(t *testing.T) {
			t.Parallel()

			if err := guard.CheckAddr(context.Background(), addr); !isSSRFBlocked(err) {
				t.Errorf("CheckAddr(%q): expected SSRFBlockedError, got %v", addr, err)
			}
		})
	}
}

// TestSSRFGuard_SharedAddressSpace verifies that the RFC 6598 shared address
// space (100.64.0.0/10, used by carrier-grade NAT) is blocked.
func TestSSRFGuard_SharedAddressSpace(t *testing.T) {
	t.Parallel()

	guard, err := egressadapter.NewSSRFGuard(egressadapter.SSRFGuardConfig{
		BlockPrivate: true,
	})
	if err != nil {
		t.Fatalf("NewSSRFGuard: %v", err)
	}

	if err := guard.CheckAddr(context.Background(), "100.64.0.1:80"); !isSSRFBlocked(err) {
		t.Errorf("CheckAddr(100.64.0.1:80): expected SSRFBlockedError, got %v", err)
	}
}

// isSSRFBlocked returns true if err is (or wraps) an *SSRFBlockedError.
func isSSRFBlocked(err error) bool {
	var e *egressadapter.SSRFBlockedError
	return errors.As(err, &e)
}

// contains is a simple substring check used in error message assertions.
func contains(s, substr string) bool {
	return len(s) >= len(substr) && (s == substr || len(substr) == 0 ||
		func() bool {
			for i := 0; i <= len(s)-len(substr); i++ {
				if s[i:i+len(substr)] == substr {
					return true
				}
			}
			return false
		}())
}

// TestSSRFGuard_GuardsAreIndependent pins the no-global-state invariant.
// Two guards constructed from different configs must not share mutable
// state — the built-in private ranges were previously a package-level
// slice populated in init(); #815 moved them onto the guard. A regression
// that reintroduced the global would cause allowed-private exemptions on
// one guard to leak into another.
func TestSSRFGuard_GuardsAreIndependent(t *testing.T) {
	t.Parallel()

	// Guard A: allows 10.0.0.0/8 as an exemption.
	guardA, err := egressadapter.NewSSRFGuard(egressadapter.SSRFGuardConfig{
		BlockPrivate:   true,
		AllowedPrivate: []string{"10.0.0.0/8"},
	})
	if err != nil {
		t.Fatalf("guardA construction: %v", err)
	}

	// Guard B: no exemptions — 10.0.0.1 must still be blocked here.
	guardB, err := egressadapter.NewSSRFGuard(egressadapter.SSRFGuardConfig{
		BlockPrivate: true,
	})
	if err != nil {
		t.Fatalf("guardB construction: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	// Guard A: 10.0.0.1 is exempted -> should NOT be blocked.
	_, errA := guardA.DialContext(ctx, "tcp", "10.0.0.1:1")
	var blockedA *egressadapter.SSRFBlockedError
	if errors.As(errA, &blockedA) {
		t.Errorf("guardA blocked 10.0.0.1 despite AllowedPrivate exemption")
	}
	// Guard B: no exemption -> must be blocked.
	_, errB := guardB.DialContext(ctx, "tcp", "10.0.0.1:1")
	var blockedB *egressadapter.SSRFBlockedError
	if !errors.As(errB, &blockedB) {
		t.Errorf("guardB did NOT block 10.0.0.1; got %v (expected SSRFBlockedError)", errB)
	}
}
