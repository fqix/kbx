//go:build !darwin

package main

import (
	"errors"
	"runtime"
)

var errUnsupported = errors.New("connecting to a cluster's network does not work on " + runtime.GOOS + " yet")

func serve(int) error   { return errUnsupported }
func install(int) error { return errUnsupported }
func uninstall() error  { return errUnsupported }
