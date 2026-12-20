package errtree

import (
	"errors"
	"testing"
)

func FuzzSingleCause(f *testing.F) {
	f.Add("")
	f.Add("AAA")
	f.Add("B")
	f.Fuzz(func(t *testing.T, s string) {
		root := errors.New("root")
		err := root
		single := len(s) < 64
		for _, c := range []byte(s[:min(len(s), 64)]) {
			if c%3 == 0 {
				single = false
				err = errors.Join(err, errors.New("other"))
			} else if c%2 == 0 {
				err = errors.Join(err, nil)
			} else {
				err = errors.Join(nil, err)
			}
		}
		if Single(err, nil) != single || Only(err, root) != single {
			t.Fatal(len(s))
		}
	})
}
