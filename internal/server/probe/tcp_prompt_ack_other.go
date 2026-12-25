//go:build !linux && !windows

package probe

import "net"

func promptAcknowledger(net.Conn) func() { return func() {} }
