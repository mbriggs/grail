package migrate

import "testing"

func TestToolURL(t *testing.T) {
	const base = "postgresql://user@localhost/shop"
	const options = "options=-c%20a.b%3D1&application_name=A+B%20C&host=%2Ftmp"
	for _, test := range []struct {
		raw, want, password string
		set                 bool
	}{
		{base, base, "", false},
		{"postgresql://user:a+b%3Ac@localhost/shop", base, "a+b:c", true},
		{base + "?password=x&" + options + "&%70assword=%20a+b%2Bc%20", base + "?" + options, " a+b+c ", true},
		{base + "?password=", base, "", true},
	} {
		got, password, set, err := toolURL(test.raw)
		if err != nil || got != test.want || password != test.password || set != test.set {
			t.Errorf("%q: got %q, %q, %t, %v", test.raw, got, password, set, err)
		}
	}
}
