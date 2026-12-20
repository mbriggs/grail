package record

type DB struct{}

func (DB) Read()                                  {}
func TransactionFunc(ctx any, db DB, fn func(DB)) {}
func AfterCommit(db DB, fn func())                {}
func AfterRollback(db DB, fn func())              {}
