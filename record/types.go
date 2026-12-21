package record

import (
	"errors"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/record/internal/txhooks"
)

type Assignment[T any] = arel.Assignment[*T]
type Predicate[T any] = arel.Predicate[*T]

// TransactionCallbacks represents a managed transaction or an idle handle.
type TransactionCallbacks = txhooks.Scope

var ErrStale = errors.New("record was changed or deleted")

var ErrUnmanagedTransaction = txhooks.ErrUnmanaged

// AfterAllTransactionsCommit runs f once after all supplied transactions
// commit. A rollback prevents delivery. With no open transactions f runs
// immediately. This does not provide atomic commit across databases.
func AfterAllTransactionsCommit(f func(), scopes ...TransactionCallbacks) error {
	return txhooks.AfterAll(f, scopes...)
}
