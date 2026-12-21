package record

import (
	"github.com/mbriggs/grail/arel"
	engine "github.com/mbriggs/grail/record/internal/core"
)

type Assignment[T any] = arel.Assignment[*T]
type Predicate[T any] = arel.Predicate[*T]
type BatchSchema[T any] = engine.BatchSchema[T]
type BatchOptions[T any] = engine.BatchOptions[T]
type BatchKey = engine.BatchKey
type Key[T any] = engine.Key[T]

// TransactionCallbacks represents a managed transaction or an idle handle.
type TransactionCallbacks = engine.Scope

var ErrStale = engine.ErrStale
var ErrTooManyRows = engine.ErrTooManyRows
var ErrUnmanagedTransaction = engine.ErrUnmanaged

func NewKey[T any](parts ...arel.Argument) Key[T] { return engine.NewKey[T](parts...) }

// AfterAllTransactionsCommit runs f once after all supplied transactions
// commit. A rollback prevents delivery. With no open transactions f runs
// immediately. This does not provide atomic commit across databases.
func AfterAllTransactionsCommit(f func(), scopes ...TransactionCallbacks) error {
	return engine.AfterAll(f, scopes...)
}
