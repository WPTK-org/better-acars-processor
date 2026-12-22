package main

import (
	"bytes"
	"context"
	"net"
	"sync"
	"sync/atomic"

	log "github.com/sirupsen/logrus"
)

const (
	// The most a UDP datagram can be, so that none is cut short.
	maxDatagram = 65535
	// Asked of the system to hold datagrams that arrive faster than they are
	// read. It may give less.
	udpReceiveBuffer = 4 << 20
)

// listenTCP reads JSON lines from whoever connects to address until ctx is
// cancelled.
func listenTCP(ctx context.Context, name, address string, handle func([]byte)) {
	retry(ctx, name, "stopped listening, trying again", func() (bool, error) {
		return acceptSession(ctx, name, address, handle)
	})
}

// acceptSession listens once, until that fails or ctx is cancelled.
func acceptSession(ctx context.Context, name, address string, handle func([]byte)) (bool, error) {
	var received atomic.Bool
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", address)
	if err != nil {
		return false, err
	}
	var connections sync.WaitGroup
	defer connections.Wait()
	// Cancelled before the wait, so that a failed listener closes what it
	// accepted.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer func() { _ = listener.Close() }()
	defer context.AfterFunc(ctx, func() { _ = listener.Close() })()
	log.Info(Success("listening for %s json on tcp %s", name, listener.Addr()))
	for {
		conn, err := listener.Accept()
		if err != nil {
			return received.Load(), err
		}
		log.Info(Success("%s sender %s connected", name, conn.RemoteAddr()))
		connections.Go(func() {
			defer func() { _ = conn.Close() }()
			defer context.AfterFunc(ctx, func() { _ = conn.Close() })()
			err := readLines(name, conn, func(line []byte) {
				received.Store(true)
				handle(line)
			})
			if err != nil && ctx.Err() == nil {
				log.Error(Attention("%s connection from %s: %v", name, conn.RemoteAddr(), err))
			}
		})
	}
}

// listenUDP reads datagrams of JSON lines sent to address until ctx is
// cancelled.
func listenUDP(ctx context.Context, name, address string, handle func([]byte)) {
	retry(ctx, name, "stopped listening, trying again", func() (bool, error) {
		return datagramSession(ctx, name, address, handle)
	})
}

// datagramSession listens once, until that fails or ctx is cancelled.
func datagramSession(ctx context.Context, name, address string, handle func([]byte)) (received bool, err error) {
	conn, err := (&net.ListenConfig{}).ListenPacket(ctx, "udp", address)
	if err != nil {
		return false, err
	}
	defer func() { _ = conn.Close() }()
	defer context.AfterFunc(ctx, func() { _ = conn.Close() })()
	if udp, ok := conn.(*net.UDPConn); ok {
		if err := udp.SetReadBuffer(udpReceiveBuffer); err != nil {
			log.Warn(Attention("%s: unable to enlarge the receive buffer: %v", name, err))
		}
	}
	log.Info(Success("listening for %s json on udp %s", name, conn.LocalAddr()))
	datagram := make([]byte, maxDatagram)
	for {
		n, _, err := conn.ReadFrom(datagram)
		if err != nil {
			return received, err
		}
		received = true
		// Reading from memory cannot fail.
		_ = readLines(name, bytes.NewReader(datagram[:n]), handle)
	}
}
