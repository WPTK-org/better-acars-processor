package main

import (
	"fmt"
	"net/netip"
	"strings"
)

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

func feedsOf(h ACARSHubConfig) []feed {
	feeds := []feed{
		{name: "acars", setting: "ACARS", ACARSJSONConnection: h.ACARS.ACARSJSONConnection, port: h.ACARS.Port},
		{name: "vdlm2", setting: "VDLM2", ACARSJSONConnection: h.VDLM2.ACARSJSONConnection, port: h.VDLM2.Port},
	}
	for i, a := range h.Additional {
		feeds = append(feeds, feed{a.Tag, fmt.Sprintf("Additional[%d]", i), a.Tag, a.ACARSJSONConnection, a.Port})
	}
	return feeds
}
