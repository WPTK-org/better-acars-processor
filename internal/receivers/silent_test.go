package receivers

import (
	"bufio"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/at-wat/mqtt-go"
)

// Another end of a connection that is there and does nothing: a machine that lost
// its power, or a program that hangs. It is one end of a pipe, so that the time
// does not have to be waited for.

// silentBroker is a connection to a broker that answers until silent is set, and
// takes what it is sent all the while.
func silentBroker(t *testing.T, silent *atomic.Bool) *mqtt.BaseClient {
	t.Helper()
	here, there := net.Pipe()
	go func() {
		defer func() { _ = there.Close() }()
		for in := bufio.NewReader(there); ; {
			kind, err := in.ReadByte()
			if err != nil {
				return
			}
			length, err := binary.ReadUvarint(in)
			if err != nil {
				return
			}
			body := make([]byte, length)
			if _, err := io.ReadFull(in, body); err != nil {
				return
			}
			if silent.Load() {
				continue
			}
			switch kind >> 4 {
			case 1: // connect
				_, _ = there.Write([]byte{0x20, 2, 0, 0})
			case 12: // ping
				_, _ = there.Write([]byte{0xd0, 0})
			}
		}
	}()
	conn := &mqtt.BaseClient{Transport: here}
	if _, err := conn.Connect(t.Context(), "made-up"); err != nil {
		t.Fatal(err)
	}
	return conn
}

// A broker that is no longer there is noticed without a message to send: one at
// QoS 0 would count as sent for ever.
func TestMQTTNoticesABrokerThatIsGone(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var silent atomic.Bool
		conn := silentBroker(t, &silent)
		ended := make(chan struct{})
		go func() {
			defer close(ended)
			watchMQTT(t.Context(), conn)
		}()
		time.Sleep(time.Hour)
		synctest.Wait()
		select {
		case <-ended:
			t.Fatal("a broker that answers was left")
		default:
		}
		silent.Store(true)
		time.Sleep(mqttKeepAlive + core.DialTimeout)
		synctest.Wait()
		select {
		case <-ended:
		default:
			t.Error("the connection is still held")
			_ = conn.Close()
		}
	})
}

// A broker that takes a message and never says so holds up a send for so long and
// no longer, and the message is worth another try.
func TestMQTTNeverAcknowledged(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var silent atomic.Bool
		client := NewMQTTClient(MQTTKey{Prefix: "test", qos: 1})
		client.cancel, client.done = func() {}, make(chan struct{})
		conn := silentBroker(t, &silent)
		client.tried(conn, nil, nil)
		silent.Store(true)
		start := time.Now()
		err := client.Publish([]byte("x"))
		if _, again := errors.AsType[*core.RetriableError](err); !again || time.Since(start) != core.DialTimeout {
			t.Errorf("%v after %s, want an error to try again after %s", err, time.Since(start), core.DialTimeout)
		}
		_ = conn.Close()
	})
}

// A program that takes no more lines holds up a send for so long and no longer,
// and the next one connects anew.
func TestForwardToOneThatStopsReading(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		here, there := net.Pipe()
		s := core.NewStore()
		defer s.Close()
		r := ForwardReceiver{Address: "192.0.2.1:5550"}
		conn := core.Keep(s, ForwardKey{"tcp", r.Address}, func() *ForwardConn { return &ForwardConn{conn: here} })
		sent := make(chan error, 1)
		go func() {
			_, err := r.Send(s, core.Delivery{Raw: []byte(`{"text":"made up"}`)})
			sent <- err
		}()
		time.Sleep(core.HTTPTimeout)
		synctest.Wait()
		select {
		case err := <-sent:
			if err == nil || conn.conn != nil {
				t.Errorf("error %v, the connection is kept: %t", err, conn.conn != nil)
			}
		default:
			t.Error("the send still waits")
			_ = there.Close()
			<-sent
		}
		_ = there.Close()
	})
}
