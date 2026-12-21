package sqlite

import "github.com/mbriggs/grail/internal/errtree"

func constraint(err error, code int, diagnostic string) bool {
	return errtree.Single(err, nil) && errtree.Single(err, func(e error) bool { return errtree.SQLiteConstraint(e, code, diagnostic) })
}
