package core

import (
	"fmt"
	"net/netip"
	"strings"
)

// The values of Transport. Unset is tcp.
const (
	TransportTCP       = "tcp"
	TransportTCPListen = "tcp-listen"
	TransportUDPListen = "udp-listen"
)

// Listens tells whether the connection waits for a sender.
func (c ACARSJSONConnection) Listens() bool {
	return c.Transport == TransportTCPListen || c.Transport == TransportUDPListen
}

// ListenIP is the address a listener's Host names, as far as can be told
// without asking the network. Unset is every address.
func ListenIP(host string) (netip.Addr, bool) {
	switch host = strings.Trim(host, "[]"); {
	case host == "":
		return netip.IPv6Unspecified(), true
	case strings.EqualFold(host, "localhost"):
		host = "127.0.0.1"
	}
	ip, err := netip.ParseAddr(host)
	return ip, err == nil
}

// Feed is one configured connection.
type Feed struct {
	// The name in logs and the setting's name under ACARSHub.
	Name, Setting string
	// The SourceTag of an additional connection's messages.
	Tag string
	ACARSJSONConnection
	Port int
}

// Used tells whether the connection is set up. A listener needs no host.
func (f Feed) Used() bool {
	return f.Port != 0 && (f.Listens() || f.Host != "")
}

func FeedsOf(h ACARSHubConfig) []Feed {
	feeds := []Feed{
		{Name: "acars", Setting: "ACARS", ACARSJSONConnection: h.ACARS.ACARSJSONConnection, Port: h.ACARS.Port},
		{Name: "vdlm2", Setting: "VDLM2", ACARSJSONConnection: h.VDLM2.ACARSJSONConnection, Port: h.VDLM2.Port},
	}
	for i, a := range h.Additional {
		feeds = append(feeds, Feed{a.Tag, fmt.Sprintf("Additional[%d]", i), a.Tag, a.ACARSJSONConnection, a.Port})
	}
	return feeds
}
