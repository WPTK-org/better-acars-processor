package receivers_test

import (
	"bufio"
	"context"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/receivers"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

// tcpLines listens on loopback and gives every line received, and the accepted
// connections.
func tcpLines(t *testing.T) (address string, lines chan string, conns chan net.Conn) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	lines, conns = make(chan string, 10), make(chan net.Conn, 10)
	done := make(chan struct{})
	var open []net.Conn
	go func() {
		defer close(done)
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			open = append(open, conn)
			conns <- conn
			go func() {
				for scanner := bufio.NewScanner(conn); scanner.Scan(); {
					lines <- scanner.Text()
				}
			}()
		}
	}()
	t.Cleanup(func() {
		_ = listener.Close()
		<-done
		for _, conn := range open {
			_ = conn.Close()
		}
	})
	return listener.Addr().String(), lines, conns
}

func receive[T any](t *testing.T, from chan T) (value T) {
	t.Helper()
	select {
	case value = <-from:
	case <-time.After(5 * time.Second):
		t.Fatal("nothing arrived")
	}
	return value
}

func forward(t *testing.T, f receivers.ForwardReceiver, s *core.Store, raw string) {
	t.Helper()
	d := core.Delivery{Message: testutil.ReceivedMessage(), Raw: []byte(raw)}
	if err := receivers.SendTo(s, &f, d); err != nil {
		t.Fatal(err)
	}
}

// The decoder's line is passed on with our mark, its numbers as they were, and
// a line already marked is not.
func TestForwardReceiver(t *testing.T) {
	address, lines, _ := tcpLines(t)
	state := core.NewStore()
	t.Cleanup(state.Close)
	f := receivers.ForwardReceiver{Address: address}
	for raw, want := range map[string]string{
		`{"vdl2":{"app":{"name":"d","proxied":true},"freq":136975000,"sig_level":-21.50,"big":12345678901234567890}}`: `{"vdl2":{"app":{"forwarded_by":["better-acars-processor"],"name":"d","proxied":true},"big":12345678901234567890,"freq":136975000,"sig_level":-21.50}}`,
		`{"timestamp":1760000000.500,"text":"<a & b>"}`:                                                               `{"app":{"forwarded_by":["better-acars-processor"]},"text":"<a & b>","timestamp":1760000000.500}`,
		`{"app":{"forwarded_by":["another"]},"label":"Q0"}`:                                                           `{"app":{"forwarded_by":["another","better-acars-processor"]},"label":"Q0"}`,
	} {
		forward(t, f, state, raw)
		if got := receive(t, lines); got != want {
			t.Errorf("got  %s\nwant %s", got, want)
		}
	}
	// Neither of these two arrives before the one that follows them.
	forward(t, f, state, `{"app":{"forwarded_by":["better-acars-processor"]},"label":"Q0"}`)
	forward(t, receivers.ForwardReceiver{Address: address, InstanceID: "me"}, state, `{"vdl2":{"app":{"forwarded_by":["me"]}}}`)
	forward(t, f, state, `{"label":"last"}`)
	if got := receive(t, lines); !strings.Contains(got, "last") {
		t.Errorf("a line that should have been kept back arrived: %s", got)
	}
}

// A peer that restarts gets the next message on a new connection.
func TestForwardReconnects(t *testing.T) {
	address, lines, conns := tcpLines(t)
	state := core.NewStore()
	t.Cleanup(state.Close)
	f := receivers.ForwardReceiver{Address: address}
	forward(t, f, state, `{"label":"1"}`)
	receive(t, lines)
	first := receive(t, conns)
	ours := core.Keep(state, receivers.ForwardKey{Protocol: "tcp", Address: address}, func() *receivers.ForwardConn { return nil })
	_ = first.Close()
	// Until the reader has seen the close.
	for deadline := time.Now().Add(5 * time.Second); !ours.Lost(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the close was not noticed")
		}
	}
	forward(t, f, state, `{"label":"2"}`)
	if got := receive(t, lines); !strings.Contains(got, `"2"`) {
		t.Errorf("got %s", got)
	}
}

func TestForwardUDP(t *testing.T) {
	var listen net.ListenConfig
	socket, err := listen.ListenPacket(context.Background(), "udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = socket.Close() })
	state := core.NewStore()
	t.Cleanup(state.Close)
	forward(t, receivers.ForwardReceiver{Address: socket.LocalAddr().String(), Protocol: "udp"}, state, `{"label":"Q0"}`)
	buffer := make([]byte, 2000)
	if err := socket.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	n, _, err := socket.ReadFrom(buffer)
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"app":{"forwarded_by":["better-acars-processor"]},"label":"Q0"}` + "\n"; string(buffer[:n]) != want {
		t.Errorf("got %q", buffer[:n])
	}
}

func TestForwardIsChecked(t *testing.T) {
	for _, c := range []struct {
		address, protocol string
		ok                bool
	}{
		{"feed.example.invalid:5550", "", true},
		{"[::1]:5550", "udp", true},
		{"feed.example.invalid", "", false},
		{":5550", "", false},
		{"127.0.0.1:5550", "mqtt", false},
	} {
		err := config.CheckOptions(config.Config{Steps: []config.ProcessingStep{{Send: receivers.ReceiverStep{Forward: receivers.ForwardReceiver{Address: c.address, Protocol: c.protocol}}}}})
		if (err == nil) != c.ok {
			t.Errorf("%q %q: %v", c.address, c.protocol, err)
		}
	}
}

// A saved message keeps its line when something forwards, so that it can still
// be forwarded once it has been read back. A row without one is not a success.
func TestForwardAfterReload(t *testing.T) {
	const line = `{"timestamp":1760000000,"label":"H1","text":"made up","raw_line":"not from input"}`
	address, lines, _ := tcpLines(t)
	forwarding := []config.ProcessingStep{{Send: receivers.ReceiverStep{Forward: receivers.ForwardReceiver{Address: address}}}}
	for name, c := range map[string]struct {
		steps []config.ProcessingStep
		kept  bool
	}{"forwards": {forwarding, true}, "does not": {nil, false}} {
		testutil.UseConfig(t, config.Config{Steps: c.steps})
		// An existing database, without the column.
		testutil.OpenDB(t, testutil.CopyFixtureDB(t))
		if err := app.Migrate(); err != nil {
			t.Fatal(err)
		}
		old, err := app.LoadSaved(core.RowRef{ID: 4})
		if err != nil || old.Raw != nil {
			t.Fatalf("%s: a row of an earlier release: %q, %v", name, old.Raw, err)
		}
		state := core.NewStore()
		t.Cleanup(state.Close)
		if err := (receivers.ReceiverStep{Forward: receivers.ForwardReceiver{Address: address}}).Send(state, core.Delivery{Message: old.APMessage}); err == nil {
			t.Errorf("%s: a message without its line counted as forwarded", name)
		}
		q := app.NewMessageQueue(1)
		var saved core.RowRef
		app.Ingest("test", "", []byte(line), q, func(item core.APMessageQeueueItem) { saved = item.Message.Row().Ref })
		item, err := app.LoadSaved(saved)
		if err != nil {
			t.Fatal(err)
		}
		if got := string(item.Raw); c.kept && got != line || !c.kept && got != "" {
			t.Errorf("%s: kept %q", name, got)
		}
		if !c.kept {
			continue
		}
		if err := (receivers.ReceiverStep{Forward: receivers.ForwardReceiver{Address: address}}).Send(state, core.Delivery{Message: item.APMessage, Raw: item.Raw}); err != nil {
			t.Fatal(err)
		}
		if got := receive(t, lines); !strings.Contains(got, "made up") {
			t.Errorf("forwarded %s", got)
		}
	}
}
