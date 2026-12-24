package receivers

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"reflect"
	"slices"
	"sync"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	log "github.com/sirupsen/logrus"
)

type ForwardReceiver struct {
	core.PublicPosting
	core.PublicationDelay
	// Where to send each message as the decoder wrote it, as host:port. The whole line is sent: SelectedFields and annotations do not apply to it. The line is saved with each message in the database, for one that is sent later; a message saved without it is not forwarded and counts as a failed send. Feeding a community service such as Airframes (https://airframes.io) needs your own station ident, set in your decoder.
	Address string `jsonschema:"required,example=feed.example.com:5550" default:"feed.example.com:5550" sendsto:"true"`
	// tcp or udp. Neither confirms that a line arrived. Over tcp, a host that vanishes is noticed when the system gives up on it, which can take 15 minutes; the lines sent until then are lost.
	Protocol string `json:",omitempty" jsonschema:"default=tcp,enum=tcp,enum=udp" default:"tcp"`
	// Added to each forwarded message, under app.forwarded_by (vdl2.app for VDLM2). A message that already lists it is not forwarded, which stops loops between instances that feed each other directly: give them the same one. acars_router (0.3.0) removes the mark, so do not forward to a router this program also reads from.
	InstanceID string `json:",omitempty" jsonschema:"default=better-acars-processor" default:"better-acars-processor"`
}

const forwardedBy = "forwarded_by"

var forwardProtocols = []string{"tcp", "udp"}

func (f ForwardReceiver) Name() string {
	return reflect.TypeOf(f).Name()
}

func (f ForwardReceiver) Info() core.ModuleInfo {
	info := core.ModuleInfo{Block: "Forward", Required: []string{"Address"}}
	if f.Address != "" {
		if host, port, err := net.SplitHostPort(f.Address); err != nil || host == "" || port == "" {
			info.Problems = append(info.Problems, fmt.Errorf("%s: Address is not host:port", info.Block))
		}
	}
	if v := f.Protocol; v != "" && !slices.Contains(forwardProtocols, v) {
		info.Problems = append(info.Problems, fmt.Errorf("%s: Protocol %q is not tcp or udp", info.Block, v))
	}
	return info
}

func (f ForwardReceiver) Configured() bool {
	return f.Address != ""
}

// markForwarded adds id to the list of instances that forwarded the line. It
// reports false when id is already there.
func markForwarded(line []byte, id string) (marked []byte, fresh bool, err error) {
	var message map[string]any
	decoder := json.NewDecoder(bytes.NewReader(line))
	decoder.UseNumber() // keeps numbers as they are written
	if err := decoder.Decode(&message); err != nil {
		return nil, false, err
	}
	// dumpvdl2 has its app object inside vdl2.
	parent := message
	if vdl2, ok := message["vdl2"].(map[string]any); ok {
		parent = vdl2
	}
	app, ok := parent["app"].(map[string]any)
	if !ok {
		if parent["app"] != nil {
			return nil, false, errors.New("app is not an object, so the message cannot be marked")
		}
		app = map[string]any{}
		parent["app"] = app
	}
	seen, _ := app[forwardedBy].([]any)
	if slices.Contains(seen, any(id)) {
		return nil, false, nil
	}
	app[forwardedBy] = append(seen, id)
	var out bytes.Buffer
	encoder := json.NewEncoder(&out) // ends the line itself
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(message); err != nil {
		return nil, false, err
	}
	return out.Bytes(), true, nil
}

// ForwardKey is the connection to an address.
type ForwardKey struct{ Protocol, Address string }

// ForwardConn is one connection, made on first use and again after it fails.
type ForwardConn struct {
	lock sync.Mutex
	conn net.Conn
	// Closed when the other end closes a TCP connection.
	gone chan struct{}
}

// Lost tells whether the other end has closed the connection.
func (c *ForwardConn) Lost() bool {
	c.lock.Lock()
	defer c.lock.Unlock()
	select {
	case <-c.gone:
		return true
	default:
		return false
	}
}

func (c *ForwardConn) Close() error {
	c.lock.Lock()
	defer c.lock.Unlock()
	return c.drop()
}

// drop closes the connection, and waits for its reader. The lock is held.
func (c *ForwardConn) drop() error {
	if c.conn == nil {
		return nil
	}
	err := c.conn.Close()
	if c.gone != nil {
		<-c.gone
	}
	c.conn, c.gone = nil, nil
	return err
}

// write sends line, connecting first if need be.
func (c *ForwardConn) write(key ForwardKey, line []byte) error {
	c.lock.Lock()
	defer c.lock.Unlock()
	// A write to a connection the other end has closed can seem to work, so
	// the reader watches for that.
	select {
	case <-c.gone:
		_ = c.drop()
	default:
	}
	if c.conn == nil {
		conn, err := core.DialContext(core.Shutdown(), key.Protocol, key.Address)
		if err != nil {
			return err
		}
		c.conn = conn
		if key.Protocol == "tcp" {
			gone := make(chan struct{})
			c.gone = gone
			go func() {
				defer close(gone)
				// Nothing is expected; this ends when the connection does.
				_, _ = io.Copy(io.Discard, conn)
			}()
		}
	}
	err := c.conn.SetWriteDeadline(time.Now().Add(core.HTTPTimeout))
	if err == nil {
		_, err = c.conn.Write(line)
	}
	if err != nil {
		_ = c.drop()
	}
	return err
}

func (f ForwardReceiver) Send(s *core.Store, d core.Delivery) (string, error) {
	if len(d.Raw) == 0 {
		return "", errors.New("the message has no line from a decoder, not forwarded")
	}
	line, fresh, err := markForwarded(d.Raw, cmp.Or(f.InstanceID, "better-acars-processor"))
	if err != nil {
		return "", err
	}
	if !fresh {
		log.Debug(core.Aside("%s: already forwarded by this instance, not sent again", f.Name()))
		return "", errLeftOut
	}
	key := ForwardKey{cmp.Or(f.Protocol, "tcp"), f.Address}
	conn := core.Keep(s, key, func() *ForwardConn { return &ForwardConn{} })
	log.Debug(core.Content("%s: calling receiver", f.Name()))
	return "", conn.write(key, line)
}
