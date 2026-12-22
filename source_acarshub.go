package main

import (
	"context"
	"net"
	"sort"
	"strings"
	"time"

	log "github.com/sirupsen/logrus"
)

type APMessageQeueueItem struct {
	ACARSMessage
	VDLM2Message
	APMessage
	// The line the message came from, as received. Not stored.
	Raw []byte
}

func (ac ACARSConnectionConfig) GetDefaultFields() (s []string) {
	a := ACARSMessage{}.Prepare()
	for f := range a {
		s = append(s, f)
	}
	sort.Strings(s)
	return s
}

func (vc VDLM2ConnectionConfig) GetDefaultFields() (s []string) {
	v := VDLM2Message{}.Prepare()
	for f := range v {
		s = append(s, f)
	}
	sort.Strings(s)
	return s
}

// Connects to ACARS and starts listening to messages
func SubscribeToACARSHub(ctx context.Context, APMessageQueue chan APMessageQeueueItem) {
	launched := false
	hub := config.ACARSProcessorSettings.ACARSHub
	if hub.ACARS.Host != "" && hub.ACARS.Port != 0 {
		go readTCP(ctx, "acars", HostPort(hub.ACARS.Host, hub.ACARS.Port), APMessageQueue)
		launched = true
	}
	if hub.VDLM2.Host != "" && hub.VDLM2.Port != 0 {
		go readTCP(ctx, "vdlm2", HostPort(hub.VDLM2.Host, hub.VDLM2.Port), APMessageQueue)
		launched = true
	}
	go HandleAPMessageQueue(APMessageQueue)
	if !launched {
		log.Warn(Attention("no acarshub subscribers set, please check configuration (%s)()", configFilePath))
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
func readTCP(ctx context.Context, name, address string, queue chan APMessageQeueueItem) {
	wait := retryMin
	for ctx.Err() == nil {
		received, err := readSession(ctx, name, address, queue)
		if ctx.Err() != nil {
			return
		}
		if received {
			wait = retryMin
		}
		if err != nil {
			log.Error(Attention("%s connection: %v", name, err))
		}
		log.Warn(Attention("%s disconnected, reconnecting in %s", name, wait))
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
func readSession(ctx context.Context, name, address string, queue chan APMessageQeueueItem) (received bool, err error) {
	log.Debug(Aside("connecting to "), Note(address), Aside(" for %s json", name))
	conn, err := dialer.DialContext(ctx, "tcp", address)
	if err != nil {
		return false, err
	}
	defer func() { _ = conn.Close() }()
	// Closing the connection unblocks the read.
	defer context.AfterFunc(ctx, func() { _ = conn.Close() })()
	log.Info(Success("connected to %s json port successfully", name))
	err = readLines(name, conn, func(line []byte) {
		received = true
		ingest(name, line, queue)
	})
	return received, err
}

// Returns Tower if the flightNumber has any text
func AircraftOrTower(flightNumber string) string {
	if strings.TrimSpace(flightNumber) == "" {
		return "Tower"
	}
	return "Aircraft"
}
