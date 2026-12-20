package core

import (
	"errors"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/record/internal/batch"
	"github.com/mbriggs/grail/record/internal/finder"
	"github.com/mbriggs/grail/record/internal/txhooks"
)

type Assignment[T any] = arel.Assignment[*T]
type Predicate[T any] = arel.Predicate[*T]
type BatchSchema[T any] = batch.Schema[T]
type BatchOptions[T any] = batch.Options[T]
type BatchKey = batch.Key
type Key[T any] = finder.Key[T]

// TransactionCallbacks represents a managed transaction or an idle handle.
type TransactionCallbacks = txhooks.Scope

var ErrStale = errors.New("record was changed or deleted")
var ErrTooManyRows = finder.ErrTooManyRows
var ErrUnmanagedTransaction = txhooks.ErrUnmanaged

func NewKey[T any](parts ...arel.Argument) Key[T] { return finder.NewKey[T](parts...) }

// AfterAllTransactionsCommit runs f once after all supplied transactions
// commit. A rollback prevents delivery. With no open transactions f runs
// immediately. This does not provide atomic commit across databases.
func AfterAllTransactionsCommit(f func(), scopes ...TransactionCallbacks) error {
	return txhooks.AfterAll(f, scopes...)
}
