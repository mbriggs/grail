// Package errtree checks whether one cause accounts for a failure.
package errtree

import "errors"

// Single lets a caller handle an expected failure only when doing so
// cannot hide another one, such as a failed rollback. Join(err, nil)
// is a wrapper. Decline to classify excessively deep or cyclic chains.
// A non-nil match stops at the first matching wrapper, even if its
// own causes branch. Without a match, require a single path to a leaf.
func Single(err error, match func(error) bool) bool {
	for depth := 0; depth < 64 && err != nil; depth++ {
		//nolint:errorlint // Inspect only this node. Recursive matching would bypass the depth bound.
		if _, failed := err.(*RollbackError); failed {
			return false
		}
		if match != nil && match(err) {
			return true
		}
		if joined, ok := err.(interface{ Unwrap() []error }); ok {
			children := joined.Unwrap()
			if len(children) != 1 {
				return false
			}
			err = children[0]
		} else {
			err = errors.Unwrap(err)
			if err == nil {
				return match == nil
			}
		}
	}
	return false
}
