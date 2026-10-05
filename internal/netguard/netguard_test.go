package netguard

import (
	"errors"
	"net"
	"net/netip"
	"testing"
	"time"
)

func TestIsPublic(t *testing.T) {
	blocked := []string{
		"127.0.0.1", "::1", "10.1.2.3", "172.16.0.1", "192.168.1.1",
		"169.254.169.254", "fe80::1", "fc00::1", "fd12:3456::1",
		"0.0.0.0", "::", "224.0.0.1", "ff02::1", "100.64.0.1",
		"::ffff:127.0.0.1", "::ffff:10.0.0.1", "255.255.255.255",
		"64:ff9b::a00:1", "64:ff9b::7f00:1", "2002:a00:1::1", "2002:c0a8:101::", "::10.0.0.1",
	}
	for _, s := range blocked {
		if IsPublic(netip.MustParseAddr(s)) {
			t.Errorf("IsPublic(%s) = true, want false", s)
		}
	}
	allowed := []string{"8.8.8.8", "1.1.1.1", "2001:4860:4860::8888", "172.32.0.1", "64:ff9b::808:808", "2002:808:808::1"}
	for _, s := range allowed {
		if !IsPublic(netip.MustParseAddr(s)) {
			t.Errorf("IsPublic(%s) = false, want true", s)
		}
	}
}

func TestControl(t *testing.T) {
	t.Cleanup(func() { Configure(true) })

	if err := Control("tcp", "127.0.0.1:993", nil); err != nil {
		t.Fatalf("default mode rejected loopback: %v", err)
	}

	Configure(false)
	for _, addr := range []string{"127.0.0.1:993", "[::1]:25", "169.254.169.254:80", "192.168.0.10:587", "[fd00::1]:143"} {
		if err := Control("tcp", addr, nil); !errors.Is(err, ErrForbiddenAddress) {
			t.Errorf("Control(%s) = %v, want ErrForbiddenAddress", addr, err)
		}
	}
	if err := Control("tcp", "93.184.216.34:993", nil); err != nil {
		t.Errorf("Control(public) = %v, want nil", err)
	}
}

// The guard must apply to real dials, after name resolution.
func TestDialerRejectsLoopback(t *testing.T) {
	t.Cleanup(func() { Configure(true) })
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	_, port, _ := net.SplitHostPort(ln.Addr().String())

	Configure(false)
	_, err = Dialer(time.Second).Dial("tcp", net.JoinHostPort("localhost", port))
	if !errors.Is(err, ErrForbiddenAddress) {
		t.Fatalf("dial err = %v, want ErrForbiddenAddress", err)
	}

	Configure(true)
	c, err := Dialer(time.Second).Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatalf("dial in allow mode: %v", err)
	}
	c.Close()
}
