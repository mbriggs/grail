//go:build !darwin && !linux

package main

import (
	"context"
	"errors"
	"io"
)

// Cross builds check the library on other targets. The local verifier
// depends on the Linux or macOS host tools.
func hostSlot(context.Context, string, io.Writer) (func(), error) {
	return nil, errors.New("local verification requires Linux or macOS")
}
