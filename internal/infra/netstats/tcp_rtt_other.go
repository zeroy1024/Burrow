//go:build !darwin && !linux && !windows

package netstats

import (
	"errors"
	"net"
	"time"
)

func TCPRTT(*net.TCPConn) (time.Duration, error) {
	return 0, errors.ErrUnsupported
}
