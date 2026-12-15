// Package errtree checks whether one cause accounts for a failure.
package errtree

import "errors"

// Single lets a caller handle an expected failure only when doing so
// cannot hide another one, such as a failed rollback. Join(err, nil)
// is a wrapper. Decline to classify excessively deep or cyclic chains.
func Single(err error) bool {
	for depth := 0; depth < 64 && err != nil; depth++ {
		if joined, ok := err.(interface{ Unwrap() []error }); ok {
			children := joined.Unwrap()
			if len(children) != 1 {
				return false
			}
			err = children[0]
		} else {
			err = errors.Unwrap(err)
			if err == nil {
				return true
			}
		}
	}
	return false
}
