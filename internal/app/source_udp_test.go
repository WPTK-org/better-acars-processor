package app_test

import (
	"context"
	"errors"
	"fmt"
	"net"
	"slices"
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

// listenUDP starts the program's sources with one that waits for datagrams.
func listenUDP(t *testing.T, port int) *app.MessageQueue {
	t.Helper()
	var c config.Config
	c.ACARSProcessorSettings.ACARSHub.ACARS.Transport = core.TransportUDPListen
	c.ACARSProcessorSettings.ACARSHub.ACARS.Host = "127.0.0.1"
	c.ACARSProcessorSettings.ACARSHub.ACARS.Port = port
	return subscribe(t, c)
}

// A datagram that was cut off spoils itself only, also when it is one line in two
// datagrams, and one that is empty or blank is nothing.
func TestUDPDatagramsThatAreCutOffOrEmpty(t *testing.T) {
	testutil.ResetStats(t)
	port := freePort(t, "udp")
	q := listenUDP(t, port)
	address := core.HostPort("127.0.0.1", port)
	sendUDP(t, address, line(madeUpACARS, "START"), q.Messages)
	// It may have been sent more than once.
	bad := app.BadLines.Load()
	c, err := net.Dial("udp", address)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	whole := line(madeUpACARS, "IN TWO PARTS")
	for _, datagram := range []string{
		"", "\n", "\r\n\r\n",
		whole[:len(whole)/2], whole[len(whole)/2:],
		line(madeUpACARS, "GOOD") + whole[:20],
		strings.TrimSuffix(line(madeUpVDLM2, "NO NEWLINE"), "\n"),
		"\xff\xfe\x00{",
		line(madeUpACARS, "THE LAST"),
	} {
		if _, err := c.Write([]byte(datagram)); err != nil {
			t.Fatal(err)
		}
	}
	var got []string
	for !slices.Contains(got, "THE LAST") {
		if text := nextText(t, q.Messages); text != "START" {
			got = append(got, text)
		}
	}
	if want := []string{"GOOD", "NO NEWLINE", "THE LAST"}; !slices.Equal(got, want) {
		t.Errorf("messages %q, want %q", got, want)
	}
	// Both halves, the start after the good line, and the rubbish.
	if n := app.BadLines.Load() - bad; n != 4 {
		t.Errorf("%d lines were skipped, want 4", n)
	}
}

// failingPackets is a connection whose nth read fails.
type failingPackets struct {
	net.PacketConn
	n int
}

func (f *failingPackets) ReadFrom(p []byte) (int, net.Addr, error) {
	if f.n--; f.n == 0 {
		return 0, nil, errors.New("made-up read error")
	}
	return f.PacketConn.ReadFrom(p)
}

// A read that fails ends the session with the reason and gives the port back, so
// that the source can listen again.
func TestUDPReadErrorGivesThePortBack(t *testing.T) {
	testutil.ResetStats(t)
	inner, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := inner.LocalAddr().String()
	c, err := net.Dial("udp", address)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	if _, err := c.Write([]byte(line(madeUpACARS, "ONE"))); err != nil {
		t.Fatal(err)
	}
	lines := 0
	received, err := app.ServeDatagrams(context.Background(), "acars", &failingPackets{PacketConn: inner, n: 2}, func([]byte) { lines++ })
	if !received || lines != 1 || err == nil || !strings.Contains(err.Error(), "made-up read error") {
		t.Errorf("received %t, %d lines, %v", received, lines, err)
	}
	again, err := net.ListenPacket("udp", address)
	if err != nil {
		t.Fatalf("the port is not free again: %v", err)
	}
	_ = again.Close()
}

// The sources of one run after another listen on the same port, as an Apply has
// them do.
func TestUDPPortIsUsedAgain(t *testing.T) {
	testutil.ResetStats(t)
	port := freePort(t, "udp")
	for round := range 10 {
		t.Run(fmt.Sprint(round), func(t *testing.T) {
			want := fmt.Sprint("ROUND ", round)
			got := sendUDP(t, core.HostPort("127.0.0.1", port), line(madeUpACARS, want), listenUDP(t, port).Messages)
			if text := core.GetAPMessageCommonFieldAsString(got.APMessage, "MessageText"); text != want {
				t.Errorf("got %q, want %q", text, want)
			}
		})
	}
}
