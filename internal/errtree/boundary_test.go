package errtree

import (
	"errors"
	"testing"
)

func FuzzSingleCause(f *testing.F) {
	f.Fuzz(func(t *testing.T, s string) {
		err := errors.New("root")
		for _, c := range []byte(s[:min(len(s), 64)]) {
			if c%2 == 0 {
				err = errors.Join(err, nil)
			} else {
				err = errors.Join(nil, err)
			}
		}
		if Single(err, nil) != (len(s) < 64) {
			t.Fatal(len(s))
		}
	})
}
