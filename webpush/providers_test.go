package webpush

import (
	"context"
	"errors"
	"net/netip"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestPushProviders(t *testing.T) {
	ctx := t.Context()
	p := Providers{Domains: []string{"Push.Example"}}
	var calls int
	answer := netip.MustParseAddr("8.8.8.8")
	p.Resolver.LookupNetIP = func(_ context.Context, _, host string) ([]netip.Addr, error) {
		calls++
		if host != "push.example" && host != "eu.push.example" {
			t.Fatal(host)
		}
		return []netip.Addr{answer}, nil
	}
	for _, raw := range []string{
		"http://push.example", "https://push.example:444", "https://push.example:",
		"https://notpush.example", "https://push.example.invalid",
		"https://user@push.example", "https://push.example/#fragment", "%",
		"https://.push.example/x", "https://a..push.example/x", "https://a%20b.push.example/x",
	} {
		if _, err := p.Resolve(ctx, raw); err == nil || calls != 0 {
			t.Fatal(raw, err, calls)
		}
		if p.Check(raw) == nil {
			t.Error("accepted", raw)
		}
	}
	for _, raw := range []string{"https://PUSH.example/device", "https://eu.push.example:443/device"} {
		before := calls
		if err := p.Check(raw); err != nil || calls != before {
			t.Error("Check looked up or refused", raw, err)
		}
		if ip, err := p.Resolve(ctx, raw); err != nil || ip != answer {
			t.Fatal(ip, err)
		}
	}
	answer = netip.MustParseAddr("127.0.0.1")
	if ip, err := p.Resolve(ctx, "https://PUSH.example/device"); err == nil || ip.IsValid() || calls != 3 {
		t.Fatal("reused a previous address", ip, err, calls)
	}
	for _, domains := range [][]string{nil, {""}} {
		p.Domains = domains
		if _, err := p.Resolve(ctx, "https://push.example."); err == nil || calls != 3 {
			t.Fatal("no domains configured", err, calls)
		}
	}
}

func TestPushProviderDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := Providers{Domains: []string{"push.example"}}
		p.Resolver.Timeout = time.Second
		p.Resolver.LookupNetIP = func(ctx context.Context, _, _ string) ([]netip.Addr, error) {
			<-ctx.Done()
			return nil, errors.New("sensitive lookup detail")
		}
		start := time.Now()
		_, err := p.Resolve(t.Context(), "https://push.example/sensitive")
		if err == nil || strings.Contains(err.Error(), "sensitive") || time.Since(start) != time.Second {
			t.Fatal(err, time.Since(start))
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err := p.Resolve(ctx, "https://push.example/device"); !errors.Is(err, context.Canceled) {
			t.Fatal("lost caller cancellation", err)
		}
	})
}
