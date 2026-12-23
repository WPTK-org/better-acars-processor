package app

import (
	"context"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	log "github.com/sirupsen/logrus"
)

// Connects to ACARS and starts listening to messages
func SubscribeToACARSHub(ctx context.Context, q *MessageQueue) {
	launched := false
	for _, f := range core.FeedsOf(core.Settings.ACARSHub) {
		if !f.Used() {
			continue
		}
		read := ReadTCP
		switch f.Transport {
		case core.TransportTCPListen:
			read = listenTCP
		case core.TransportUDPListen:
			read = listenUDP
		}
		address := core.HostPort(f.Host, f.Port)
		// A listener has no connection to report as down.
		if !f.Listens() {
			SourceDisconnected(f.Name)
		}
		handle := func(line []byte) { Ingest(f.Name, f.Tag, line, q, q.Add) }
		q.Running.Go(func() { read(ctx, f.Name, address, handle) })
		launched = true
	}
	if !launched {
		log.Warn(core.Attention("no acarshub subscribers set, please check configuration (%s)", core.ConfigFilePath))
	} else {
		log.Debug(core.Aside("launched acarshub subscribers"))
	}
}

// The wait before reconnecting doubles from retryMin to retryMax, and starts
// again once a connection has delivered something.
const (
	retryMin = time.Second
	retryMax = 30 * time.Second
)

// ReadTCP reads JSON lines from address until ctx is cancelled, reconnecting
// whenever the connection fails or ends.
func ReadTCP(ctx context.Context, name, address string, handle func([]byte)) {
	retry(ctx, name, "disconnected, reconnecting", func() (bool, error) {
		received, err := ReadSession(ctx, name, address, handle)
		SourceAttemptEnded(name)
		return received, err
	})
}

// retry runs session, again each time it ends, until ctx is cancelled. A
// session reports whether it delivered anything.
func retry(ctx context.Context, name, ended string, session func() (bool, error)) {
	wait := retryMin
	for ctx.Err() == nil {
		received, err := session()
		if ctx.Err() != nil {
			return
		}
		if received {
			wait = retryMin
		}
		if err != nil {
			log.Error(core.Attention("%s connection: %v", name, err))
		}
		log.Warn(core.Attention("%s %s in %s", name, ended, wait))
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		wait = min(2*wait, retryMax)
	}
}

// ReadSession reads one connection until it ends.
func ReadSession(ctx context.Context, name, address string, handle func([]byte)) (received bool, err error) {
	log.Debug(core.Aside("connecting to "), core.Note(address), core.Aside(" for %s json", name))
	conn, err := core.Dialer.DialContext(ctx, "tcp", address)
	if err != nil {
		return false, err
	}
	defer func() { _ = conn.Close() }()
	// Closing the connection unblocks the read.
	defer context.AfterFunc(ctx, func() { _ = conn.Close() })()
	log.Info(core.Success("connected to %s json port successfully", name))
	SourceConnected(name)
	defer SourceDisconnected(name)
	err = ReadLines(name, conn, func(line []byte) {
		received = true
		SourceDelivered(name)
		handle(line)
	})
	return received, err
}
