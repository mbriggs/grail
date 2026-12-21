package record

import (
	"context"

	"github.com/mbriggs/grail/record/internal/core"
)

type DB struct{}

func (DB) Read()                                                {}
func (DB) Query(ctx context.Context, sql string, args ...any)   {}
func TransactionFunc(ctx any, db DB, fn func(DB))               {}
func AfterCommit(db DB, fn func())                              {}
func AfterRollback(db DB, fn func())                            {}
func Callbacks(DB) core.Scope                                   { return core.Scope{} }
func AfterAllTransactionsCommit(f func(), scopes ...core.Scope) {}
