package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestReturnPath(t *testing.T) {
	a := app{links: linkVerifier(nil)}
	const target = "/searches?q=two%20words&from=%2Fhome"
	sign := func(payload string, expiry time.Time) string {
		t.Helper()
		value, err := a.links.SignURL(payload, expiry)
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
	valid := sign("return:"+target, time.Now().Add(time.Minute))
	for _, token := range []string{
		valid + "x", sign("return:"+target, time.Unix(1, 0)), sign("mention:1", time.Time{}),
		sign("return://elsewhere.test", time.Time{}), sign("return:/%2felsewhere.test", time.Time{}),
		sign("return:https://elsewhere.test", time.Time{}), sign("return:/x%0d%0a", time.Time{}),
	} {
		r := httptest.NewRequest("POST", "/session?return_to=/wrong", nil)
		r.AddCookie(&http.Cookie{Name: "return_to", Value: token})
		if path := a.returnPath(r); path != "/" {
			t.Errorf("unexpected path %q", path)
		}
	}
	for _, tc := range []struct {
		method, dest, frame, path string
		wantAge                   int
	}{
		{"GET", "document", "", target, 900},
		{"GET", "document", "", "/", -1},
		{"GET", "document", "", "/%2Felsewhere.test", -1},
		{"GET", "document", "", "/searches?q=" + strings.Repeat("a", 2048), -1},
		{"POST", "document", "", target, 0},
		{"GET", "image", "", target, 0},
		{"GET", "document", "edit", target, 0},
		{"GET", "", "", target, 0},
	} {
		r := httptest.NewRequest(tc.method, tc.path, nil)
		r.Host = "elsewhere.test"
		r.Header.Set("Sec-Fetch-Dest", tc.dest)
		r.Header.Set("Turbo-Frame", tc.frame)
		r.AddCookie(&http.Cookie{Name: "return_to", Value: valid})
		w := httptest.NewRecorder()
		a.requestLogin(w, r)
		cookies := w.Result().Cookies()
		if tc.wantAge == 0 {
			if len(cookies) != 0 {
				t.Error("overwrote destination", tc)
			}
			continue
		}
		if len(cookies) != 1 || cookies[0].Name != "return_to" || cookies[0].MaxAge != tc.wantAge {
			t.Fatal(tc, cookies)
		}
		if tc.wantAge > 0 {
			login := httptest.NewRequest("POST", "/session", nil)
			login.AddCookie(cookies[0])
			if got := a.returnPath(login); got != target {
				t.Fatal(got)
			}
		}
	}
}
