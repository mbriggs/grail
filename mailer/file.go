package mailer

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"time"
)

// FileDelivery returns a local delivery callback. Keep dir open and private
// for the worker's lifetime. A retry with the same Message-ID replaces the
// previous .eml. Files contain MIME bytes only, without the Bcc envelope.
func FileDelivery(dir *os.Root) func(context.Context, Message) error {
	return func(ctx context.Context, m Message) error {
		if dir == nil {
			return errors.New("mailer: missing outbox")
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		wire, err := m.Encode(time.Now())
		if err != nil {
			return err
		}
		name := fmt.Sprintf("%x.eml", sha256.Sum256([]byte(m.ID)))
		return publishFile(ctx, dir, name, wire)
	}
}

// Write beside the destination so readers only open complete messages.
func publishFile(ctx context.Context, dir *os.Root, name string, wire []byte) (err error) {
	tmp := "." + rand.Text()
	file, err := dir.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, dir.Remove(tmp))
		}
	}()
	_, err = file.Write(wire)
	if err = errors.Join(err, file.Close(), ctx.Err()); err != nil {
		return err
	}
	return dir.Rename(tmp, name)
}
