package domain

import (
	"context"
	"database/sql"
	"errors"
	"net"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"github.com/mbriggs/grail/record/sqlite"
)

var ErrPushEndpoint = errors.New("invalid push subscription")

type lookupIP func(context.Context, string, string) ([]netip.Addr, error)

func (s PushSubscription) resolve(ctx context.Context, lookup lookupIP) (netip.Addr, error) {
	u, err := url.Parse(s.Endpoint)
	if err != nil || u.Scheme != "https" || u.User != nil || strings.Contains(s.Endpoint, "#") || strings.HasSuffix(u.Host, ":") || (u.Port() != "" && u.Port() != "443") {
		return netip.Addr{}, ErrPushEndpoint
	}
	host := strings.ToLower(u.Hostname())
	if !pushHost(host) {
		return netip.Addr{}, ErrPushEndpoint
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	ips, err := lookup(ctx, "ip", host)
	if err == nil {
		for _, ip := range ips {
			if publicPushIP(ip) {
				return ip, nil
			}
		}
	}
	return netip.Addr{}, ErrPushEndpoint
}

func pushHost(host string) bool {
	for _, service := range []string{"jmt17.google.com", "fcm.googleapis.com", "updates.push.services.mozilla.com", "web.push.apple.com", "notify.windows.com"} {
		if host == service || strings.HasSuffix(host, "."+service) {
			return true
		}
	}
	return false
}

// Restrict IPv6 to global unicast space and exclude special-purpose
// networks that netip.IsGlobalUnicast includes (see Once's Surfguard).
func publicPushIP(ip netip.Addr) bool {
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.Zone() != "" || (ip.Is6() && !netip.MustParsePrefix("2000::/3").Contains(ip)) {
		return false
	}
	for _, cidr := range []string{"0.0.0.0/8", "100.64.0.0/10", "168.63.129.16/32", "192.0.0.0/24", "192.0.2.0/24", "192.88.99.0/24", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "240.0.0.0/4", "2001::/23", "2001:db8::/32", "2002::/16", "3fff::/20"} {
		if netip.MustParsePrefix(cidr).Contains(ip) {
			return false
		}
	}
	return true
}

func (s PushSubscription) Register(ctx context.Context, db *sql.DB, token string) error {
	return s.register(ctx, db, token, net.DefaultResolver.LookupNetIP)
}

func (s PushSubscription) register(ctx context.Context, db *sql.DB, token string, lookup lookupIP) error {
	if s.P256dhKey == "" || s.AuthKey == "" || len(s.Endpoint) > 4096 || len(s.P256dhKey) > 512 || len(s.AuthKey) > 512 {
		return ErrPushEndpoint
	}
	if _, err := s.resolve(ctx, lookup); err != nil {
		return err
	}
	// DNS can take seconds. Only reserve the writer after it finishes, then
	// recheck the session and deduplicate concurrent registrations atomically.
	return sqlite.TransactionFunc(ctx, db, func(tx *sqlite.Tx) error {
		user, err := Resume(ctx, tx, token)
		if err != nil {
			return err
		}
		now := time.Now().UnixMicro()
		_, err = tx.ExecContext(ctx, `INSERT INTO push_subscriptions(user_id,endpoint,p256dh_key,auth_key,user_agent,created_at,updated_at)
 VALUES(?,?,?,?,?,?,?) ON CONFLICT(user_id,endpoint,p256dh_key,auth_key)
 DO UPDATE SET updated_at=max(push_subscriptions.updated_at+1,excluded.updated_at)`, user, s.Endpoint, s.P256dhKey, s.AuthKey, s.UserAgent, now, now)
		return err
	})
}
