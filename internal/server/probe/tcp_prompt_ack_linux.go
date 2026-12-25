package probe

import (
	"net"
	"syscall"
)

// promptAcknowledger prepares a client connection for immediate TCP
// acknowledgements and returns a function to call after every read.
//
// No call that disables Nagle's algorithm was found in the 5.2 client's network
// modules. With Nagle on, a second small packet waits until the first one is
// acknowledged, so the 40 ms delayed acknowledgement of Linux becomes input lag
// for reliable actions. Linux leaves quick-ACK mode by itself, so it is
// requested again after each read, which also sends the pending one.
func promptAcknowledger(connection net.Conn) func() {
	tcp, ok := connection.(*net.TCPConn)
	if !ok {
		return func() {}
	}
	raw, err := tcp.SyscallConn()
	if err != nil {
		return func() {}
	}
	return func() {
		_ = raw.Control(func(descriptor uintptr) {
			_ = syscall.SetsockoptInt(int(descriptor), syscall.IPPROTO_TCP, syscall.TCP_QUICKACK, 1)
		})
	}
}
