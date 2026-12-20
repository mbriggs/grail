package model

import (
	"errors"
	"iter"

	"github.com/mbriggs/grail/internal/errtree"
)

// Issues returns validation issues for any model when validation is the
// only cause of err. A shared response handler must propagate other failures,
// including errors joined with a validation error.
func Issues(err error) (iter.Seq[Issue], bool) {
	type validation interface {
		error
		All() iter.Seq[Issue]
	}
	if !errtree.Single(err, nil) {
		return nil, false
	}
	issues, ok := errors.AsType[validation](err)
	if !ok {
		return nil, false
	}
	return issues.All(), true
}
