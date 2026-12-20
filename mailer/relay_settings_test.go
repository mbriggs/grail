package mailer

import "testing"

func TestImplicitTLSDefaultPort(t *testing.T) {
	for _, tc := range []struct{ tls, port, want string }{{"true", "", "465"}, {"false", "", "587"}, {"true", "2465", "2465"}} {
		r, err := relaySettings(func(k string) string {
			switch k {
			case "SMTP_TLS":
				return tc.tls
			case "SMTP_PORT":
				return tc.port
			}
			return ""
		}, "localhost")
		if err != nil || r.port != tc.want {
			t.Fatalf("settings: %+v, %v; want port %s", r, err, tc.want)
		}
	}
}
