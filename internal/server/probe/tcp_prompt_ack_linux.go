package probe

import (
	"net"
	"syscall"
)

// promptAcknowledger prepares a client connection for immediate TCP
// acknowledgements and returns a function to call after every read.
//
// The 5.2 client never disables Nagle's algorithm: while one small packet is
// unacknowledged it holds back the next. A delayed acknowledgement on this side
// (40 ms on Linux, 40 to 200 ms on Windows) then becomes input lag for reliable
// actions. Linux leaves quick-ACK mode by itself, so it is requested again
// after each read, which also sends the pending acknowledgement.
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
