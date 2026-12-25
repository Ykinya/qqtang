package probe

import (
	"net"
	"syscall"
	"unsafe"
)

// SIO_TCP_SET_ACK_FREQUENCY from mstcpip.h: _WSAIOW(IOC_VENDOR, 23).
const sioTCPSetAckFrequency = 0x98000017

// promptAcknowledger prepares a client connection for immediate TCP
// acknowledgements and returns a function to call after every read.
//
// The 5.2 client never disables Nagle's algorithm: while one small packet is
// unacknowledged it holds back the next. A delayed acknowledgement on this side
// (40 to 200 ms on Windows) then becomes input lag for reliable actions. An ACK
// frequency of one disables the delay for this socket. Windows versions without
// this control keep their default behavior.
func promptAcknowledger(connection net.Conn) func() {
	if tcp, ok := connection.(*net.TCPConn); ok {
		if raw, err := tcp.SyscallConn(); err == nil {
			_ = raw.Control(func(descriptor uintptr) {
				frequency, returned := uint32(1), uint32(0)
				_ = syscall.WSAIoctl(syscall.Handle(descriptor), sioTCPSetAckFrequency,
					(*byte)(unsafe.Pointer(&frequency)), uint32(unsafe.Sizeof(frequency)), nil, 0, &returned, nil, 0)
			})
		}
	}
	return func() {}
}
