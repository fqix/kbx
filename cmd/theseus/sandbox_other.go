//go:build !linux

package main

// checkSandbox says why Theseus's interface cannot start here: only Linux has
// such a reason (sandbox_linux.go).
func checkSandbox(string) error { return nil }
