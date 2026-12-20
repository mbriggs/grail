package web

import (
	"fmt"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
)

// App assembles the browser request stack around an ordinary mux. Mount
// non-browser endpoints such as signed webhooks separately. An empty Hosts
// list leaves host restrictions to the deployment's front end. Entries match
// the full Host authority, including any explicit port, case insensitively.
type App struct {
	Hosts          []string
	TrustedProxies string
	Forms          FormProtection
	Scripts        *ScriptPolicy
}

// Handler validates deployment settings at startup. Request IDs are assigned
// before rejection. Only accepted hosts reach proxy and form processing.
func (a App) Handler(mux http.Handler) (http.Handler, error) {
	if mux == nil {
		return nil, fmt.Errorf("web: missing app handler")
	}
	hosts := make(map[string]bool, len(a.Hosts))
	for _, host := range a.Hosts {
		if !validAuthority(host) {
			return nil, fmt.Errorf("web: invalid host %q", host)
		}
		hosts[strings.ToLower(host)] = true
	}
	next := ReportErrors(mux)
	if a.Scripts != nil {
		next = a.Scripts.Handler(next)
	}
	next, err := TrustProxies(a.Forms.Handler(next), a.TrustedProxies)
	if err != nil {
		return nil, err
	}
	return RequestIDs(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Content-Security-Policy", "frame-ancestors 'none'; object-src 'none'; base-uri 'self'")
		if len(hosts) > 0 && (!validAuthority(r.Host) || !hosts[strings.ToLower(r.Host)]) {
			http.Error(w, "Unrecognized host.", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})), nil
}

func validAuthority(host string) bool {
	if strings.HasPrefix(host, "[") {
		if strings.HasSuffix(host, "]") {
			addr, err := netip.ParseAddr(host[1 : len(host)-1])
			return err == nil && addr.Is6() && addr.Zone() == ""
		}
		pair, err := netip.ParseAddrPort(host)
		return err == nil && pair.Addr().Is6() && pair.Addr().Zone() == "" && pair.Port() != 0
	}
	if !scriptHost.MatchString(host) {
		return false
	}
	_, port, hasPort := strings.Cut(host, ":")
	if !hasPort {
		return true
	}
	n, err := strconv.ParseUint(port, 10, 16)
	return err == nil && n > 0
}
