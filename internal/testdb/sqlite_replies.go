package testdb

import (
	"context"
	"database/sql/driver"
)

// SQLiteReplies runs real SQLite transactions and changes only the replies
// database/sql receives. A nil hook leaves that operation unchanged.
type SQLiteReplies struct {
	Base             driver.Driver
	DSN              string
	Commit, Rollback func(error) error
}

func (c SQLiteReplies) Driver() driver.Driver { return c.Base }

func (c SQLiteReplies) Connect(context.Context) (driver.Conn, error) {
	conn, err := c.Base.Open(c.DSN)
	if err != nil {
		return nil, err
	}
	return sqliteReplyConn{conn, c}, nil
}

type sqliteReplyConn struct {
	driver.Conn
	replies SQLiteReplies
}

func (c sqliteReplyConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	tx, err := c.Conn.(driver.ConnBeginTx).BeginTx(ctx, opts)
	if err != nil {
		return nil, err
	}
	return sqliteReplyTx{tx, c.replies}, nil
}

type sqliteReplyTx struct {
	driver.Tx
	replies SQLiteReplies
}

func (tx sqliteReplyTx) Commit() error {
	err := tx.Tx.Commit()
	if tx.replies.Commit != nil {
		return tx.replies.Commit(err)
	}
	return err
}

func (tx sqliteReplyTx) Rollback() error {
	err := tx.Tx.Rollback()
	if tx.replies.Rollback != nil {
		return tx.replies.Rollback(err)
	}
	return err
}
