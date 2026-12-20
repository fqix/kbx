package main

import (
	"regexp"
	"testing"
)

func TestInstanceID(t *testing.T) {
	a, b := instanceID("/home/a/.config/theseus"), instanceID("/tmp/other")
	if a == b {
		t.Fatalf("two data directories share the instance ID %q", a)
	}
	// D-Bus: dot-separated elements that do not start with a digit
	if re := regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*(\.[A-Za-z_][A-Za-z0-9_]*)+$`); !re.MatchString(a) {
		t.Fatalf("%q is not a valid D-Bus name", a)
	}
}
