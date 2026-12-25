package relay

import (
	"fmt"
	"strconv"
	"strings"
)

// Port is a port of the pods.
type Port struct {
	Number int  `json:"number"`
	UDP    bool `json:"udp,omitempty"`
}

// String returns the port as ParsePort takes it, such as 8080 or 53/udp.
func (p Port) String() string {
	if p.UDP {
		return strconv.Itoa(p.Number) + "/udp"
	}
	return strconv.Itoa(p.Number)
}

// ParsePort parses a port such as 8080 or 53/udp.
func ParsePort(s string) (Port, error) {
	number, udp := strings.CutSuffix(s, "/udp")
	n, err := strconv.ParseUint(number, 10, 16)
	if err != nil || n == 0 {
		return Port{}, fmt.Errorf("%q is not a port", s)
	}
	return Port{Number: int(n), UDP: udp}, nil
}

func (p Port) network() string {
	if p.UDP {
		return "udp"
	}
	return "tcp"
}
