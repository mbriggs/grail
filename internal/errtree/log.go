package errtree

import (
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strings"
)

// AppendCauses names what fmt.Errorf and errors.Join wrapped, and the first database code.
// Neither can hold a message. Reuse the bounded walk so that a cyclic wrapper can't hang.
func AppendCauses(attrs []slog.Attr, err error) []slog.Attr {
	var types []string
	var code slog.Attr
	Each(err, func(cause error) {
		name := fmt.Sprintf("%T", cause)
		wrapper := strings.HasPrefix(name, "*fmt.wrapError") || name == "*errors.joinError"
		if !wrapper && !slices.Contains(types, name) && len(types) < 8 {
			types = append(types, name)
		}
		if code.Key == "" {
			code = databaseCode(cause)
		}
	})
	// The type of err itself is in the entry already.
	if len(types) > 0 && (len(types) > 1 || types[0] != fmt.Sprintf("%T", err)) {
		attrs = append(attrs, slog.String("cause_types", strings.Join(types, " ")))
	}
	if code.Key != "" {
		attrs = append(attrs, code)
	}
	return attrs
}

// databaseCode reads PostgreSQL's and SQLite's codes, which both drivers have on pointers.
func databaseCode(cause error) slog.Attr {
	//nolint:errorlint // Inspect one node of the bounded walk. errors.As would traverse cycles.
	switch e := cause.(type) {
	case interface{ SQLState() string }:
		if state := e.SQLState(); sqlState.MatchString(state) {
			return slog.String("sqlstate", state)
		}
	case interface{ Code() int }:
		return slog.Int("error_code", e.Code())
	}
	return slog.Attr{}
}

var sqlState = regexp.MustCompile(`^[0-9A-Z]{5}$`)
