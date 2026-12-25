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
// See the Linux version for the reason. An ACK frequency of one asks Windows not
// to delay acknowledgements on this socket; versions without this control keep
// their default. The gain is measured on Linux only: Windows does not delay
// acknowledgements on loopback, which is all the tests can use.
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
