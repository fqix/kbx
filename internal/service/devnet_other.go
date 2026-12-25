//go:build !darwin && !linux && !windows

package service

import (
	"context"
	"errors"
)

func elevate(context.Context, string, ...string) error {
	return errors.New("connecting to a cluster's network does not work on this operating system")
}

func systemProxy() bool { return false }
