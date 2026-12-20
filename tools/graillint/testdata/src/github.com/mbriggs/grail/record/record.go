package record

import "github.com/mbriggs/grail/record/internal/txhooks"

type DB struct{}

func (DB) Read()                                                   {}
func TransactionFunc(ctx any, db DB, fn func(DB))                  {}
func AfterCommit(db DB, fn func())                                 {}
func AfterRollback(db DB, fn func())                               {}
func Callbacks(DB) txhooks.Scope                                   { return txhooks.Scope{} }
func AfterAllTransactionsCommit(f func(), scopes ...txhooks.Scope) {}
