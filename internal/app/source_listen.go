package app

import (
	"bytes"
	"context"
	"errors"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	log "github.com/sirupsen/logrus"
)

const (
	// The most a UDP datagram can be, so that none is cut short.
	maxDatagram = 65535
	// Asked of the system to hold datagrams that arrive faster than they are
	// read. It may give less.
	udpReceiveBuffer = 4 << 20
	// The most datagrams that wait to be handled, and the most bytes in them. A few
	// a second is a busy feed, and saving can stop for some seconds.
	maxWaitingDatagrams     = 4096
	maxWaitingDatagramBytes = 16 << 20
)

var (
	// The most senders one TCP listener serves at once. A station has a few;
	// the limit bounds what a stranger who reaches the port can use.
	MaxSenders = 32
	// How long a TCP sender may send nothing before it is dropped. A decoder can
	// be quiet all night, and one that has gone is found by TCP keep-alive.
	SenderIdleTimeout = 24 * time.Hour
)

// idleConn fails a read that waits longer than senderIdleTimeout.
type idleConn struct{ net.Conn }

func (c idleConn) Read(b []byte) (int, error) {
	if err := c.SetReadDeadline(time.Now().Add(SenderIdleTimeout)); err != nil {
		return 0, err
	}
	return c.Conn.Read(b)
}

// listenTCP reads JSON lines from whoever connects to address until ctx is
// cancelled.
func listenTCP(ctx context.Context, name, address string, handle func([]byte)) {
	retry(ctx, name, "stopped listening, trying again", func() (bool, error) {
		return acceptSession(ctx, name, address, handle)
	})
}

// acceptSession listens once, until that fails or ctx is cancelled.
func acceptSession(ctx context.Context, name, address string, handle func([]byte)) (bool, error) {
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", address)
	if err != nil {
		return false, err
	}
	return ServeSenders(ctx, name, listener, handle)
}

// ServeSenders serves whoever connects to listener until it is closed or ctx is
// cancelled, and then closes it and every connection.
func ServeSenders(ctx context.Context, name string, listener net.Listener, handle func([]byte)) (bool, error) {
	var received atomic.Bool
	log.Info(core.Success("listening for %s json on tcp %s", name, listener.Addr()))
	SourceListening(name)
	// Declared before the wait so that it runs after it: a connection that is
	// still delivering must not be able to touch the state after it is cleared.
	defer SourceNotListening(name)
	var connections sync.WaitGroup
	defer connections.Wait()
	// Cancelled before the wait, so that a closed listener closes what it
	// accepted.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer func() { _ = listener.Close() }()
	defer context.AfterFunc(ctx, func() { _ = listener.Close() })()
	places := make(chan struct{}, MaxSenders)
	wait := retryMin
	for {
		conn, err := listener.Accept()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return received.Load(), err
			}
			// Such as too many open files: the senders connected are still fine.
			log.Error(core.Attention("%s: unable to accept a sender, trying again in %s: %v", name, wait, err))
			select {
			case <-ctx.Done():
				return received.Load(), err
			case <-time.After(wait):
			}
			wait = min(2*wait, retryMax)
			continue
		}
		wait = retryMin
		select {
		case places <- struct{}{}:
		default:
			if n, say := seen.another(name + " refused"); say {
				log.Warn(core.Attention("%s: %d senders are connected, refusing %s and any more (%d refused so far)", name, MaxSenders, conn.RemoteAddr(), n))
			}
			_ = conn.Close()
			continue
		}
		if n, say := seen.another(name + " connected"); say {
			log.Info(core.Success("%s sender %s connected (%d connections so far)", name, conn.RemoteAddr(), n))
		}
		connections.Go(func() {
			defer func() { <-places }()
			defer func() { _ = conn.Close() }()
			defer context.AfterFunc(ctx, func() { _ = conn.Close() })()
			err := ReadLines(name, idleConn{conn}, func(line []byte) {
				received.Store(true)
				SourceDelivered(name)
				handle(line)
			})
			if err != nil && ctx.Err() == nil {
				if n, say := seen.another(name + " failed"); say {
					log.Error(core.Attention("%s connection from %s: %v (%d failed so far)", name, conn.RemoteAddr(), err, n))
				}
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

// datagramSession binds address and serves it once, until that fails or ctx is
// cancelled.
func datagramSession(ctx context.Context, name, address string, handle func([]byte)) (received bool, err error) {
	conn, err := (&net.ListenConfig{}).ListenPacket(ctx, "udp", address)
	if err != nil {
		return false, err
	}
	return serveDatagrams(ctx, name, conn, handle)
}

// serveDatagrams reads datagrams from conn until it fails or ctx is cancelled,
// and then closes it.
func serveDatagrams(ctx context.Context, name string, conn net.PacketConn, handle func([]byte)) (received bool, err error) {
	defer func() { _ = conn.Close() }()
	defer context.AfterFunc(ctx, func() { _ = conn.Close() })()
	if udp, ok := conn.(*net.UDPConn); ok {
		if err := udp.SetReadBuffer(udpReceiveBuffer); err != nil {
			log.Warn(core.Attention("%s: unable to enlarge the receive buffer: %v", name, err))
		} else if got := receiveBuffer(udp); got < udpReceiveBuffer {
			log.Info(core.Content("%s: the system holds %d KB of what arrives by UDP, not the %d KB asked for, so a part of a burst can be lost. To change that, set net.core.rmem_max to %d on the host", name, got>>10, udpReceiveBuffer>>10, udpReceiveBuffer))
		}
	}
	log.Info(core.Success("listening for %s json on udp %s", name, conn.LocalAddr()))
	SourceListening(name)
	defer SourceNotListening(name)
	// Handling a line saves it, which waits while the database is busy. What the
	// system drops meanwhile it tells nobody, so reading does not wait for that. One
	// goroutine handles them, in the order they came.
	waiting := make(chan []byte, maxWaitingDatagrams)
	var waitingBytes atomic.Int64
	handled := make(chan struct{})
	go func() {
		defer close(handled)
		for lines := range waiting {
			// Reading from memory cannot fail.
			_ = ReadLines(name, bytes.NewReader(lines), handle)
			waitingBytes.Add(-int64(len(lines)))
		}
	}()
	defer func() {
		close(waiting)
		<-handled
	}()
	datagram := make([]byte, maxDatagram)
	for {
		n, _, err := conn.ReadFrom(datagram)
		if err != nil {
			return received, err
		}
		received = true
		SourceDelivered(name)
		if waitingBytes.Load()+int64(n) <= maxWaitingDatagramBytes {
			select {
			case waiting <- bytes.Clone(datagram[:n]):
				waitingBytes.Add(int64(n))
				continue
			default:
			}
		}
		countDropped(name, "arrived by UDP faster than it could be saved")
		if n, say := seen.another(name + " datagrams dropped"); say {
			log.Warn(core.Attention("%s: datagrams arrive faster than they can be saved, dropped one (%d dropped so far)", name, n))
		}
	}
}
