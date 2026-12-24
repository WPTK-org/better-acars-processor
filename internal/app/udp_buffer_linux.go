package app

import (
	"net"
	"syscall"
)

// receiveBuffer is how much the system holds for conn. It cuts a larger size to
// net.core.rmem_max without an error, and answers with twice the size, for what it
// needs itself.
func receiveBuffer(conn *net.UDPConn) (size int) {
	raw, err := conn.SyscallConn()
	if err != nil {
		return 0
	}
	_ = raw.Control(func(fd uintptr) {
		size, _ = syscall.GetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_RCVBUF)
	})
	return size / 2
}
