//go:build !darwin && !linux && !windows

package main

import (
	"errors"
	"runtime"
)

var errUnsupported = errors.New("connecting to a cluster's network does not work on " + runtime.GOOS + " yet")

func serve(user) error   { return errUnsupported }
func install(user) error { return errUnsupported }
func uninstall() error   { return errUnsupported }
