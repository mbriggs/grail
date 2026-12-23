package record

import (
	"context"

	"github.com/mbriggs/grail/record/internal/txhooks"
)

type DB struct{}

func (DB) Read()                                                   {}
func (DB) Query(ctx context.Context, sql string, args ...any)      {}
func (DB) Transaction(ctx any, fn func(DB) error) error            { return nil }
func (DB) AfterCommit(fn func()) error                             { return nil }
func TransactionFunc(ctx any, db DB, fn func(DB))                  {}
func AfterCommit(db DB, fn func())                                 {}
func AfterRollback(db DB, fn func())                               {}
func Callbacks(DB) txhooks.Scope                                   { return txhooks.Scope{} }
func AfterAllTransactionsCommit(f func(), scopes ...txhooks.Scope) {}
