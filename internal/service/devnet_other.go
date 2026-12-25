//go:build !darwin

package service

import (
	"context"
	"errors"
)

func elevate(context.Context, string, ...string) error {
	return errors.New("connecting to a cluster's network works only on macOS yet")
}

func systemProxy() bool { return false }
