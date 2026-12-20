package publichttp

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"testing"
	"testing/synctest"
	"time"
)

func TestAddressPolicy(t *testing.T) {
	for _, s := range []string{
		"", "not-an-ip", "0.0.0.0", "0.255.255.255", "127.0.0.0", "127.0.0.1", "127.255.255.255",
		"10.0.0.0", "10.255.255.255", "172.16.0.0", "172.31.255.255", "192.168.0.0", "192.168.255.255",
		"169.254.0.1", "169.254.169.254", "169.254.255.255", "100.64.0.1", "100.127.255.255",
		"::ffff:192.168.1.1", "::ffff:10.0.0.1", "::ffff:172.16.0.1", "::ffff:169.254.169.254", "::ffff:93.184.216.34",
		"::192.168.1.1", "::10.0.0.1", "::169.254.169.254", "::93.184.216.34",
		"64:ff9b::a9fe:a9fe", "64:ff9b::a00:5", "64:ff9b:1::a00:1", "64:ff9b:1::808:808", "64:ff9b:1:ffff::1",
		"::ffff:0:169.254.169.254", "::ffff:0:a9fe:a9fe", "::ffff:0:127.0.0.1", "::ffff:0:192.168.0.1",
		"2002:a9fe:a9fe::", "2001::1", "::1", "fd00:ec2::254", "fe80::1", "ff02::1", "2001:db8::1", "2001:2::1",
		"64:ff9b::a83f:8110", "64:ff9b::808:808%en0",
	} {
		ip, _ := netip.ParseAddr(s)
		if public(ip) {
			t.Errorf("admitted %q", s)
		}
	}
	for _, s := range []string{"93.184.216.34", "8.8.8.8", "64:ff9b::808:808", "2606:4700:4700::1111"} {
		if !public(netip.MustParseAddr(s)) {
			t.Errorf("blocked %q", s)
		}
	}
}

func TestLookupPolicy(t *testing.T) {
	var answers []netip.Addr
	tr := Transport{LookupNetIP: func(context.Context, string, string) ([]netip.Addr, error) { return answers, nil }}
	lookup := func() (netip.Addr, error) { return tr.Resolve(t.Context(), "news.example") }
	var dns *net.DNSError
	if _, err := lookup(); !errors.As(err, &dns) || !dns.IsNotFound {
		t.Errorf("empty answer: %v", err)
	}
	answers = append(answers, netip.MustParseAddr("192.168.1.1"))
	if _, err := lookup(); !errors.Is(err, errDestination) {
		t.Error(err)
	}
	nat64 := netip.MustParseAddr("64:ff9b::808:808")
	answers = append(answers, nat64)
	if ip, err := lookup(); err != nil || ip != nat64 {
		t.Errorf("NAT64 destination changed to %v: %v", ip, err)
	}
	answers = answers[:1]
	v6, v4 := netip.MustParseAddr("2606:4700:4700::1111"), netip.MustParseAddr("93.184.216.34")
	for _, want := range []netip.Addr{v6, v4} {
		answers = append(answers, want)
		if ip, err := lookup(); err != nil || ip != want {
			t.Errorf("%v: %v, %v", answers, ip, err)
		}
	}
}

func TestLookupDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tr := Transport{Timeout: time.Second, LookupNetIP: func(ctx context.Context, _, _ string) ([]netip.Addr, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		}}
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		defer cancel()
		start := time.Now()
		if _, err := tr.Resolve(ctx, "news.example"); !errors.Is(err, context.DeadlineExceeded) || time.Since(start) != time.Second {
			t.Fatalf("lookup took %v: %v", time.Since(start), err)
		}
		tr.Timeout = 0
		start = time.Now()
		if _, err := tr.Resolve(context.Background(), "news.example"); !errors.Is(err, context.DeadlineExceeded) || time.Since(start) != 7*time.Second {
			t.Fatalf("default lookup took %v: %v", time.Since(start), err)
		}
		cancel()
		if _, err := tr.Resolve(ctx, "news.example"); !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	})
}

func TestResolveCanceledReply(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	transport := Transport{LookupNetIP: func(context.Context, string, string) ([]netip.Addr, error) {
		cancel()
		return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
	}}
	addr, err := transport.Resolve(ctx, "example.org")
	if addr.IsValid() || !errors.Is(err, context.Canceled) {
		t.Fatal(addr, err)
	}
}
