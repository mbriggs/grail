package txhooks

type Scope struct{}

func (Scope) AfterCommit(f func())   {}
func (Scope) AfterRollback(f func()) {}
