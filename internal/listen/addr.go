package listen

import (
	"fmt"
	"net"
	"strconv"
)

// Validate requires the process bind address to be 127.0.0.1 with a TCP port.
// A host of localhost, an unspecified address, or any other IP is refused.
func Validate(addr string) (string, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return "", fmt.Errorf("listen address %q: host must be 127.0.0.1", addr)
	}
	if host != "127.0.0.1" {
		return "", fmt.Errorf("listen address %q: host must be 127.0.0.1", addr)
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 {
		return "", fmt.Errorf("listen address %q: host must be 127.0.0.1", addr)
	}
	return net.JoinHostPort(host, port), nil
}
