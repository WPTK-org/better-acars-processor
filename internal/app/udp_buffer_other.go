//go:build !linux

package app

import "net"

// receiveBuffer is how much the system holds for conn: what was asked for, or
// asking failed.
func receiveBuffer(*net.UDPConn) int { return udpReceiveBuffer }
