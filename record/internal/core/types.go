package core

import (
	"errors"
	"github.com/mbriggs/grail/arel"
)

type Assignment[T any] = arel.Assignment[*T]
type Predicate[T any] = arel.Predicate[*T]

var ErrStale = errors.New("record was changed or deleted")
