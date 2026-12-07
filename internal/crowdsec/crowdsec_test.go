package crowdsec

import (
	"net/netip"
	"testing"
	"time"

	"github.com/comfuzio/edgecache/internal/config"
)

func TestApplyStream(t *testing.T) {
	b := New(config.CrowdSecConfig{})
	now := time.Now()
	ip := netip.MustParseAddr
	b.apply(streamAnswer{New: []decision{
		{Duration: "4h", Scope: "Ip", Type: "ban", Value: "203.0.113.5"},
		{Duration: "4h", Scope: "ip", Type: "ban", Value: "2001:db8::1"},
		{Duration: "4h", Scope: "Range", Type: "ban", Value: "198.51.100.0/24"},
		{Duration: "4h", Scope: "Ip", Type: "ban", Value: "192.0.2.9/32"}, // a /32 is an IP
		{Duration: "4h", Scope: "Ip", Type: "captcha", Value: "192.0.2.10"},
		{Duration: "-1s", Scope: "Ip", Type: "ban", Value: "192.0.2.11"},
		{Duration: "4h", Scope: "Country", Type: "ban", Value: "XX"},
	}}, true, now)
	for _, c := range []struct {
		ip      string
		blocked bool
	}{
		{"203.0.113.5", true}, {"2001:db8::1", true}, {"198.51.100.200", true}, {"192.0.2.9", true},
		{"192.0.2.10", false}, {"192.0.2.11", false}, {"203.0.113.6", false},
	} {
		if got := b.Blocked(ip(c.ip)); got != c.blocked {
			t.Errorf("%s: blocked=%v", c.ip, got)
		}
	}
	if d := b.snap.Load(); len(d.ips) != 3 || len(d.ranges) != 1 {
		t.Fatalf("snapshot %d ips %d ranges", len(d.ips), len(d.ranges))
	}

	// A later pull removes and adds.
	b.apply(streamAnswer{
		Deleted: []decision{{Duration: "-3h", Scope: "Ip", Type: "ban", Value: "203.0.113.5"}, {Scope: "Range", Type: "ban", Value: "198.51.100.0/24"}},
		New:     []decision{{Duration: "1h", Scope: "Ip", Type: "ban", Value: "203.0.113.7"}},
	}, false, now)
	if b.Blocked(ip("203.0.113.5")) || b.Blocked(ip("198.51.100.200")) || !b.Blocked(ip("203.0.113.7")) || !b.Blocked(ip("2001:db8::1")) {
		t.Fatal("incremental pull applied wrong")
	}

	// Startup replaces everything.
	b.apply(streamAnswer{New: []decision{{Duration: "1h", Scope: "Ip", Type: "ban", Value: "203.0.113.8"}}}, true, now)
	if b.Blocked(ip("203.0.113.7")) || !b.Blocked(ip("203.0.113.8")) {
		t.Fatal("startup pull did not replace")
	}
}

func TestBanExpires(t *testing.T) {
	b := New(config.CrowdSecConfig{})
	b.apply(streamAnswer{New: []decision{{Duration: "10ms", Scope: "Ip", Type: "ban", Value: "203.0.113.5"}}}, true, time.Now())
	if !b.Blocked(netip.MustParseAddr("203.0.113.5")) {
		t.Fatal("not banned")
	}
	time.Sleep(20 * time.Millisecond)
	if b.Blocked(netip.MustParseAddr("203.0.113.5")) {
		t.Fatal("ban outlived its duration")
	}
}

func TestNilBouncer(t *testing.T) {
	var b *Bouncer
	if b.Blocked(netip.MustParseAddr("192.0.2.1")) || b.LAPIEnabled() || b.AppSecEnabled() || b.AppSecAll() {
		t.Fatal("nil bouncer should do nothing")
	}
	b.Run(t.Context())
}
