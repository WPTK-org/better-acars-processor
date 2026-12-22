package main

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"sort"
	"strings"
	"time"

	log "github.com/sirupsen/logrus"
)

func (ac ACARSConnectionConfig) GetDefaultFields() (s []string) {
	a := ACARSMessage{}.GetDefaultFields()
	for f := range a {
		s = append(s, f)
	}
	sort.Strings(s)
	return s
}

func (vc VDLM2ConnectionConfig) GetDefaultFields() (s []string) {
	v := VDLM2Message{}.GetDefaultFields()
	for f := range v {
		s = append(s, f)
	}
	sort.Strings(s)
	return s
}

// The values of Transport. Unset is tcp.
const (
	transportTCP       = "tcp"
	transportTCPListen = "tcp-listen"
	transportUDPListen = "udp-listen"
)

// listens tells whether the connection waits for a sender.
func (c ACARSJSONConnection) listens() bool {
	return c.Transport == transportTCPListen || c.Transport == transportUDPListen
}

// listenIP is the address a listener's Host names, as far as can be told
// without asking the network. Unset is every address.
func listenIP(host string) (netip.Addr, bool) {
	switch host = strings.Trim(host, "[]"); {
	case host == "":
		return netip.IPv6Unspecified(), true
	case strings.EqualFold(host, "localhost"):
		host = "127.0.0.1"
	}
	ip, err := netip.ParseAddr(host)
	return ip, err == nil
}

// feed is one configured connection.
type feed struct {
	// The name in logs and the setting's name under ACARSHub.
	name, setting string
	// The SourceTag of an additional connection's messages.
	tag string
	ACARSJSONConnection
	port int
}

// used tells whether the connection is set up. A listener needs no host.
func (f feed) used() bool {
	return f.port != 0 && (f.listens() || f.Host != "")
}

func (h ACARSHubConfig) feeds() []feed {
	feeds := []feed{
		{name: "acars", setting: "ACARS", ACARSJSONConnection: h.ACARS.ACARSJSONConnection, port: h.ACARS.Port},
		{name: "vdlm2", setting: "VDLM2", ACARSJSONConnection: h.VDLM2.ACARSJSONConnection, port: h.VDLM2.Port},
	}
	for i, a := range h.Additional {
		feeds = append(feeds, feed{a.Tag, fmt.Sprintf("Additional[%d]", i), a.Tag, a.ACARSJSONConnection, a.Port})
	}
	return feeds
}

// Connects to ACARS and starts listening to messages
func SubscribeToACARSHub(ctx context.Context, q *messageQueue) {
	launched := false
	for _, f := range config.ACARSProcessorSettings.ACARSHub.feeds() {
		if !f.used() {
			continue
		}
		read := readTCP
		switch f.Transport {
		case transportTCPListen:
			read = listenTCP
		case transportUDPListen:
			read = listenUDP
		}
		address := HostPort(f.Host, f.port)
		// A listener has no connection to report as down.
		if !f.listens() {
			sourceDisconnected(f.name)
		}
		handle := func(line []byte) { ingest(f.name, f.tag, line, q, q.add) }
		q.running.Go(func() { read(ctx, f.name, address, handle) })
		launched = true
	}
	if !launched {
		log.Warn(Attention("no acarshub subscribers set, please check configuration (%s)", configFilePath))
	} else {
		log.Debug(Aside("launched acarshub subscribers"))
	}
}

// The wait before reconnecting doubles from retryMin to retryMax, and starts
// again once a connection has delivered something.
const (
	retryMin = time.Second
	retryMax = 30 * time.Second
)

// readTCP reads JSON lines from address until ctx is cancelled, reconnecting
// whenever the connection fails or ends.
func readTCP(ctx context.Context, name, address string, handle func([]byte)) {
	retry(ctx, name, "disconnected, reconnecting", func() (bool, error) {
		return readSession(ctx, name, address, handle)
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
			log.Error(Attention("%s connection: %v", name, err))
		}
		log.Warn(Attention("%s %s in %s", name, ended, wait))
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		wait = min(2*wait, retryMax)
	}
}

var dialer = net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}

// readSession reads one connection until it ends.
func readSession(ctx context.Context, name, address string, handle func([]byte)) (received bool, err error) {
	log.Debug(Aside("connecting to "), Note(address), Aside(" for %s json", name))
	conn, err := dialer.DialContext(ctx, "tcp", address)
	if err != nil {
		return false, err
	}
	defer func() { _ = conn.Close() }()
	// Closing the connection unblocks the read.
	defer context.AfterFunc(ctx, func() { _ = conn.Close() })()
	log.Info(Success("connected to %s json port successfully", name))
	sourceConnected(name)
	defer sourceDisconnected(name)
	err = readLines(name, conn, func(line []byte) {
		received = true
		sourceDelivered(name)
		handle(line)
	})
	return received, err
}
