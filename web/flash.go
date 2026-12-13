package web

import "net/http"

// Flash maps short, untrusted cookie codes to application-owned display text.
// Use it only for presentation. Codes are visible and editable by the client.
type Flash map[string]string

func (f Flash) Set(w http.ResponseWriter, r *http.Request, code string) {
	if _, ok := f[code]; ok {
		flashCookie(w, r, code, 60)
	}
}

func (f Flash) Take(w http.ResponseWriter, r *http.Request) string {
	c, err := r.Cookie(HostCookieName(r, "grail_flash"))
	if err != nil {
		return ""
	}
	flashCookie(w, r, "", -1)
	return f[c.Value]
}

func flashCookie(w http.ResponseWriter, r *http.Request, code string, age int) {
	http.SetCookie(w, &http.Cookie{Name: HostCookieName(r, "grail_flash"), Value: code, MaxAge: age, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: IsHTTPS(r)})
}
