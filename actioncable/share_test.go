package actioncable_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/mbriggs/grail/actioncable"
)

// One address can't take every connection, and gets its places back.
func TestConnectionShare(t *testing.T) {
	const office, home, socket = "192.0.2.1:1", "192.0.2.2:1", "@"
	for name, tc := range map[string]struct {
		total, share int
		from         []string // Everyone but the last gets in.
		last         int
	}{
		"an eighth for one":      {16, 0, []string{office, office, office}, 503},
		"room for another":       {16, 0, []string{office, office, home}, 101},
		"one IPv6 network":       {8, 0, []string{"[2001:db8::1]:1", "[2001:db8::2]:1"}, 503},
		"at least one":           {2, 0, []string{office, home}, 101},
		"a share of its own":     {4, 4, []string{office, office, office, office}, 101},
		"the total still counts": {2, 4, []string{office, office, home}, 503},
		"nobody has an address":  {4, 0, []string{socket, socket, socket, socket}, 101},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			cable := &actioncable.Server{MaxConnections: tc.total, MaxPerIP: tc.share,
				ConnectNative: func(*http.Request) (actioncable.Connection, error) { return actioncable.Connection{}, nil }}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				r.RemoteAddr = r.Header.Get("From-Address")
				cable.ServeHTTP(w, r)
			}))
			defer server.Close()
			dial := func(address string) (*websocket.Conn, int) {
				ws, res, err := websocket.Dial(ctx, server.URL, &websocket.DialOptions{Subprotocols: []string{actioncable.Protocol}, HTTPHeader: http.Header{"From-Address": {address}}})
				if res == nil {
					t.Fatal(err)
				}
				return ws, res.StatusCode
			}
			last := len(tc.from) - 1
			var open []*websocket.Conn
			for _, address := range tc.from[:last] {
				ws, status := dial(address)
				if status != 101 {
					t.Fatalf("%s was refused: %d", address, status)
				}
				open = append(open, ws)
			}
			ws, status := dial(tc.from[last])
			if status != tc.last {
				t.Fatalf("status %d, want %d", status, tc.last)
			}
			if ws != nil {
				open = append(open, ws)
			}
			for _, ws := range open {
				_ = ws.CloseNow()
			}
			for {
				ws, status := dial(tc.from[last])
				if ws != nil {
					_ = ws.CloseNow()
					return
				}
				if status != 503 {
					t.Fatal(status)
				}
				time.Sleep(5 * time.Millisecond) // The server is still closing the others.
			}
		})
	}
	if (&actioncable.Server{MaxPerIP: -1, ConnectNative: func(*http.Request) (actioncable.Connection, error) { return actioncable.Connection{}, nil }}).Check() == nil {
		t.Error("accepted a negative share")
	}
}
