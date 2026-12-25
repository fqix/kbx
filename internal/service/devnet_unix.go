//go:build !windows

package service

import (
	"os"
	"strconv"
)

// tunUser returns the options that tell theseus-tun who may use it.
func tunUser() ([]string, error) { return []string{"--uid", strconv.Itoa(os.Getuid())}, nil }
