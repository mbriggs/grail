// Command reset-password recovers an account from the server console.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"unicode/utf8"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/internal/boot"
	"github.com/mbriggs/grail/report"
)

func main() {
	ctx := report.WithSubscriber(context.Background(), "log", report.Log(nil))
	if err := run(ctx, os.Args[1:], os.Stdin); err != nil {
		slog.Error("Campfire password reset failed", "error", err)
		os.Exit(1)
	}
	fmt.Println("Password has been reset")
}

func run(ctx context.Context, args []string, in io.Reader) (result error) {
	if len(args) != 1 {
		return errors.New("usage: reset-password EMAIL < password-file")
	}
	// Allow a single line ending after the 72-byte bcrypt limit. Read
	// one extra byte so an oversized password is never truncated.
	raw, err := io.ReadAll(io.LimitReader(in, 75))
	if err != nil {
		return err
	}
	password, crlf := strings.CutSuffix(string(raw), "\r\n")
	if !crlf {
		password = strings.TrimSuffix(password, "\n")
	}
	if !utf8.ValidString(password) || strings.ContainsAny(password, "\r\n\x00") {
		return accounts.ErrPassword
	}
	db, err := boot.Database(ctx)
	if err != nil {
		return err
	}
	defer func() { result = errors.Join(result, db.Close()) }()
	return accounts.AdminResetPassword(ctx, db, args[0], password)
}
