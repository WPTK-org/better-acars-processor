package receivers

import (
	"cmp"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"net"
	"net/url"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/at-wat/mqtt-go"
	log "github.com/sirupsen/logrus"
	"golang.org/x/net/websocket"
)

type MQTTReceiver struct {
	core.PublicPosting
	core.PublicationDelay
	// The broker, which must speak MQTT 3.1.1. Use mqtt:// or, for TLS, mqtts://, with the port.
	Broker string `jsonschema:"required,example=mqtt://broker:1883" default:"mqtt://broker:1883" secret:"true" sendsto:"true"`
	// User name, if the broker asks for one.
	Username string `json:",omitempty"`
	// Password that goes with Username. MQTT 3.1.1 has no password without one.
	Password string `json:",omitempty" secret:"true"`
	// The client ID to connect with. Unset makes a new one at each start. A broker allows one connection for each ID, so give another MQTT receiver on the same broker one of its own, unless its settings are all the same.
	ClientID string `json:",omitempty"`
	// Messages are published as JSON to <TopicPrefix>/message, and <TopicPrefix>/status holds online or offline.
	TopicPrefix string `json:",omitempty" jsonschema:"default=better-acars-processor" default:"better-acars-processor"`
	// MQTT quality of service: 0, 1 or 2. With 1 or 2 a message the broker did not acknowledge is sent again, so it may arrive twice.
	QoS int `json:",omitempty" jsonschema:"default=0,minimum=0,maximum=2" default:"0"`
	// Announce an event entity to Home Assistant through MQTT discovery, under the homeassistant prefix. It appears once the first message is sent.
	HomeAssistant bool `json:",omitempty" jsonschema:"default=false" default:"false"`
}

const (
	mqttDefaultPrefix = "better-acars-processor"
	// Where Home Assistant looks for discovery and says that it has started.
	homeAssistantPrefix = "homeassistant"
	homeAssistantStatus = homeAssistantPrefix + "/status"
	// Longest the announcements, and the goodbye at a stop, may take.
	mqttAnnounceTimeout = 5 * time.Second
	mqttKeepAlive       = 30 * time.Second
	// The wait before connecting again doubles from the first up to the second.
	mqttRetryMost = 30 * time.Second
	// How long a connection has to last for the wait to start over.
	mqttSettled = time.Minute
)

// The first wait before connecting again. Tests lower it.
var MQTTRetryFirst = time.Second

var (
	mqttSchemes    = []string{"mqtt", "tcp", "mqtts", "tls", "ssl", "ws", "wss"}
	notInDiscovery = regexp.MustCompile(`[^A-Za-z0-9_-]`)
)

func (m MQTTReceiver) Name() string {
	return reflect.TypeOf(m).Name()
}

func (m MQTTReceiver) Info() core.ModuleInfo {
	info := core.ModuleInfo{Block: "MQTT", Required: []string{"Broker"}}
	problem := func(format string, args ...any) {
		info.Problems = append(info.Problems, fmt.Errorf(info.Block+": "+format, args...))
	}
	if m.Broker != "" {
		// The value is not repeated: it can hold a password.
		if u, err := url.Parse(m.Broker); err != nil || !slices.Contains(mqttSchemes, u.Scheme) || u.Host == "" ||
			u.Port() == "" && u.Scheme != "ws" && u.Scheme != "wss" {
			problem("Broker is not an address such as mqtt://broker:1883")
		} else if u.User != nil {
			problem("put the user name and password of Broker in Username and Password")
		}
	}
	if p := m.TopicPrefix; strings.ContainsAny(p, "+#") || strings.HasSuffix(p, "/") {
		problem("TopicPrefix %q may not hold + or #, or end in /", p)
	}
	if m.Password != "" && m.Username == "" {
		problem("Password needs a Username")
	}
	if m.QoS < 0 || m.QoS > 2 {
		problem("QoS: %d is not 0, 1 or 2", m.QoS)
	}
	return info
}

func (m *MQTTReceiver) Secrets() []core.SecretSetting {
	return []core.SecretSetting{{Name: "Broker", Value: &m.Broker}, {Name: "Password", Value: &m.Password}}
}

func (m MQTTReceiver) Configured() bool {
	return m.Broker != ""
}

// MQTTKey is one connection: the settings it is made from.
type MQTTKey struct {
	Broker, username, password, clientID, Prefix string
	qos                                          byte
	homeAssistant                                bool
}

// mqttClient is a connection to a broker, made at the first send and made again
// whenever it is lost.
type mqttClient struct {
	key    MQTTKey
	lock   sync.Mutex
	closed bool
	// Set once connecting has started: cancel stops it and done says it has.
	cancel context.CancelFunc
	done   chan struct{}
	// The latest connection, the network connection under it, and why the last
	// attempt to connect failed, nil if it did not.
	conn    *mqtt.BaseClient
	network net.Conn
	failure error
	// Closed while it is known whether there is a connection: from when one is
	// announced, or could not be made, until it is lost.
	known chan struct{}
	// Announcements made because Home Assistant started.
	births sync.WaitGroup
}

func NewMQTTClient(key MQTTKey) *mqttClient {
	if key.clientID == "" {
		key.clientID = fmt.Sprintf("%s-%08x", mqttDefaultPrefix, rand.Uint32()) // #nosec G404 -- a client ID, not a secret
	}
	return &mqttClient{key: key, known: make(chan struct{})}
}

// Start starts connecting, if that has not been done.
func (c *mqttClient) Start() error {
	c.lock.Lock()
	defer c.lock.Unlock()
	if c.closed {
		return errors.New("stopping")
	}
	if c.done == nil {
		// Not shutdownContext: the goodbye is sent after that is cancelled.
		ctx, cancel := context.WithCancel(context.Background())
		c.cancel, c.done = cancel, make(chan struct{})
		go c.Run(ctx)
	}
	return nil
}

// tried notes how an attempt to connect ended, for the sends that wait for it.
func (c *mqttClient) tried(conn *mqtt.BaseClient, network net.Conn, failure error) {
	c.lock.Lock()
	defer c.lock.Unlock()
	if failure == nil {
		c.conn, c.network = conn, network
	}
	c.failure = failure
	select {
	case <-c.known:
	default:
		close(c.known)
	}
}

// Run keeps a connection to the broker until ctx is cancelled. The last one is
// left open for Close.
func (c *mqttClient) Run(ctx context.Context) {
	defer close(c.done)
	wait := MQTTRetryFirst
	for ctx.Err() == nil {
		conn, network, err := c.connect(ctx)
		if err != nil {
			err = core.RedactError(err)
			c.tried(nil, nil, err)
			log.Debug(core.Aside("MQTT: unable to connect: %s", err))
		} else {
			connected := time.Now()
			c.tried(conn, network, nil)
			watchMQTT(ctx, conn)
			if ctx.Err() != nil {
				return
			}
			c.lock.Lock()
			c.known = make(chan struct{})
			c.lock.Unlock()
			log.Debug(core.Aside("MQTT: connection lost"))
			// Not at once: a broker that drops each connection, as it does
			// when two clients share an ID, would be connected to every second.
			if time.Since(connected) >= mqttSettled {
				wait = MQTTRetryFirst
			}
		}
		select {
		case <-ctx.Done():
		case <-time.After(wait):
		}
		wait = min(2*wait, mqttRetryMost)
	}
}

// DeadlineConn gives up on a write that the broker does not take, which would
// otherwise hold up every send after it. The deadline is cleared again, as a
// websocket writes pongs of its own. A write that fails may have sent half a
// packet, after which the broker reads nothing, so it closes the connection.
type DeadlineConn struct{ net.Conn }

// Close bounds what closing writes, such as a websocket's close frame.
func (d DeadlineConn) Close() error {
	_ = d.SetWriteDeadline(time.Now().Add(core.DialTimeout))
	return d.Conn.Close()
}

func (d DeadlineConn) Write(b []byte) (int, error) {
	if err := d.SetWriteDeadline(time.Now().Add(core.DialTimeout)); err != nil {
		return 0, err
	}
	n, err := d.Conn.Write(b)
	if err != nil {
		_ = d.Conn.Close()
		return n, err
	}
	// No matter if this fails: the bytes are written, and a broker that read a
	// goodbye has closed the connection by now.
	_ = d.SetWriteDeadline(time.Time{})
	return n, nil
}

// dialMQTT opens the transport to a broker, and also returns the network
// connection under it, which can be closed whatever the transport is doing. A
// websocket is dialled here: the library's handshake cannot be interrupted.
func dialMQTT(ctx context.Context, broker string) (*mqtt.BaseClient, net.Conn, error) {
	u, err := url.Parse(broker)
	if err != nil {
		return nil, nil, err
	}
	port := "80"
	switch u.Scheme {
	case "ws":
	case "wss":
		port = "443"
	default:
		dialer := core.GuardedDialer(core.Dialer, u.Hostname())
		conn, err := mqtt.DialContext(ctx, broker, mqtt.WithDialer(&dialer))
		if err != nil {
			return nil, nil, err
		}
		network, ok := conn.Transport.(net.Conn)
		if !ok {
			return nil, nil, errors.New("the connection is not a network connection")
		}
		if secured, ok := network.(*tls.Conn); ok {
			network = secured.NetConn()
		}
		return conn, network, nil
	}
	dialer := core.GuardedDialer(core.Dialer, u.Hostname())
	network, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(u.Hostname(), cmp.Or(u.Port(), port)))
	if err != nil {
		return nil, nil, err
	}
	transport := network
	if u.Scheme == "wss" {
		transport = tls.Client(network, &tls.Config{ServerName: u.Hostname(), MinVersion: tls.VersionTLS12})
	}
	config, err := websocket.NewConfig(u.String(), "https://"+u.Host)
	if err != nil {
		_ = network.Close()
		return nil, nil, err
	}
	config.Protocol = []string{"mqtt"}
	stop := context.AfterFunc(ctx, func() { _ = network.Close() })
	ws, err := websocket.NewClient(config, transport)
	if !stop() && err == nil {
		err = ctx.Err()
	}
	if err != nil {
		_ = network.Close()
		return nil, nil, err
	}
	ws.PayloadType = websocket.BinaryFrame
	return &mqtt.BaseClient{Transport: ws}, network, nil
}

// connect makes one connection and announces it.
func (c *mqttClient) connect(ctx context.Context) (*mqtt.BaseClient, net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, core.DialTimeout)
	defer cancel()
	conn, network, err := dialMQTT(ctx, c.key.Broker)
	if err != nil {
		return nil, nil, err
	}
	if n, ok := conn.Transport.(net.Conn); ok {
		conn.Transport = DeadlineConn{n}
	}
	if c.key.homeAssistant {
		conn.Handle(mqtt.HandlerFunc(func(m *mqtt.Message) { c.received(conn, m) }))
	}
	// Closing is the only way out of a TLS handshake that gets no answer.
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	_, err = conn.Connect(ctx, c.key.clientID,
		mqtt.WithUserNamePassword(c.key.username, c.key.password),
		mqtt.WithKeepAlive(uint16(mqttKeepAlive/time.Second)),
		mqtt.WithCleanSession(true),
		mqtt.WithWill(c.status("offline")))
	if !stop() && err == nil {
		err = ctx.Err()
	}
	if err != nil {
		_ = conn.Close()
		return nil, nil, err
	}

	announce, done := context.WithTimeout(ctx, mqttAnnounceTimeout)
	defer done()
	if c.key.homeAssistant {
		if _, err := conn.Subscribe(announce, mqtt.Subscription{Topic: homeAssistantStatus}); err != nil {
			log.Warn(core.Attention("MQTT: unable to subscribe to %s: %s", homeAssistantStatus, err))
		}
	}
	c.announce(announce, conn)
	return conn, network, nil
}

// watchMQTT pings the broker and returns when the connection is lost, or ctx
// is cancelled.
func watchMQTT(ctx context.Context, conn *mqtt.BaseClient) {
	ticker := time.NewTicker(mqttKeepAlive)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-conn.Done():
			return
		case <-ticker.C:
			ping, cancel := context.WithTimeout(ctx, core.DialTimeout)
			err := conn.Ping(ping)
			cancel()
			if err != nil && ctx.Err() == nil {
				_ = conn.Close()
				<-conn.Done()
				return
			}
		}
	}
}

// status is the retained message that says whether we are there.
func (c *mqttClient) status(state string) *mqtt.Message {
	return &mqtt.Message{Topic: c.key.Prefix + "/status", Payload: []byte(state), QoS: mqtt.QoS(c.key.qos), Retain: true}
}

// received announces again when Home Assistant says it has started.
func (c *mqttClient) received(conn *mqtt.BaseClient, m *mqtt.Message) {
	if m.Topic != homeAssistantStatus || string(m.Payload) != "online" {
		return
	}
	c.lock.Lock()
	defer c.lock.Unlock()
	if !c.closed {
		// Not here: publishing waits for a reply, which this would hold up.
		c.births.Go(func() {
			ctx, cancel := context.WithTimeout(context.Background(), mqttAnnounceTimeout)
			defer cancel()
			c.announce(ctx, conn)
		})
	}
}

// announce publishes the discovery message, if asked for, and that we are on
// line.
func (c *mqttClient) announce(ctx context.Context, conn *mqtt.BaseClient) {
	var messages []*mqtt.Message
	if c.key.homeAssistant {
		messages = append(messages, c.discovery())
	}
	for _, message := range append(messages, c.status("online")) {
		if err := conn.Publish(ctx, message); err != nil {
			log.Warn(core.Attention("MQTT: unable to publish to %s: %s", message.Topic, err))
		}
	}
}

// discovery describes an event entity to Home Assistant. The template adds the
// event type, so that the published message stays as it is.
func (c *mqttClient) discovery() *mqtt.Message {
	id := notInDiscovery.ReplaceAllString(c.key.Prefix, "_")
	// Only texts, which always marshal.
	payload, _ := json.Marshal(map[string]any{
		"name":               "Message",
		"unique_id":          id + "_message",
		"state_topic":        c.key.Prefix + "/message",
		"event_types":        []string{"message"},
		"value_template":     "{{ dict(value_json, event_type='message') | to_json }}",
		"availability_topic": c.key.Prefix + "/status",
		"device":             map[string]any{"identifiers": []string{id}, "name": c.key.Prefix},
	})
	return &mqtt.Message{Topic: homeAssistantPrefix + "/event/" + id + "/config", Payload: payload, QoS: mqtt.QoS(c.key.qos)}
}

// connection is the connection once it has been announced. It waits for an
// attempt to connect that is the first, or the first since the connection was
// lost, but not for the ones after a failure.
func (c *mqttClient) connection(ctx context.Context) (*mqtt.BaseClient, error) {
	if err := c.Start(); err != nil {
		return nil, err
	}
	c.lock.Lock()
	known := c.known
	c.lock.Unlock()
	select {
	case <-known:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	c.lock.Lock()
	defer c.lock.Unlock()
	return c.conn, c.failure
}

func (c *mqttClient) Publish(payload []byte) error {
	ctx, cancel := context.WithTimeout(core.Shutdown(), core.DialTimeout)
	defer cancel()
	conn, err := c.connection(ctx)
	if err != nil {
		// Nothing was sent.
		return &core.RetriableError{Err: fmt.Errorf("not connected to the MQTT broker: %w", err)}
	}
	err = conn.Publish(ctx, &mqtt.Message{Topic: c.key.Prefix + "/message", Payload: payload, QoS: mqtt.QoS(c.key.qos)})
	if err != nil && c.key.qos > 0 {
		// The broker may have it, but did not say so. A second copy is what this
		// quality of service allows, and better than none.
		return &core.RetriableError{Err: err}
	}
	return err
}

// Close says goodbye and disconnects.
func (c *mqttClient) Close() error {
	c.lock.Lock()
	c.closed = true
	cancel, done := c.cancel, c.done
	c.lock.Unlock()
	if done == nil {
		return nil
	}
	cancel()
	<-done
	c.births.Wait()
	conn := c.conn
	if conn == nil {
		return nil
	}
	select {
	case <-conn.Done():
		// Lost: the broker has published the will already.
		return nil
	default:
	}
	ctx, stop := context.WithTimeout(context.Background(), mqttAnnounceTimeout)
	defer stop()
	// A clean disconnect drops the Last Will, so say it ourselves.
	err := errors.Join(conn.Publish(ctx, c.status("offline")), conn.Disconnect(ctx))
	// A failed DISCONNECT leaves the connection open, and nothing else would
	// end the wait for it.
	if err != nil {
		_ = c.network.Close()
	}
	select {
	case <-conn.Done():
	case <-time.After(mqttAnnounceTimeout):
		_ = c.network.Close()
		err = errors.Join(err, errors.New("MQTT: the connection did not close"))
	}
	return err
}

func (m MQTTReceiver) Send(s *core.Store, d core.Delivery) (string, error) {
	payload, err := json.Marshal(d.Message)
	if err != nil {
		return "", err
	}
	key := MQTTKey{m.Broker, m.Username, m.Password, m.ClientID, cmp.Or(m.TopicPrefix, mqttDefaultPrefix), byte(m.QoS), m.HomeAssistant} // #nosec G115 -- loading the config checks that QoS is 0, 1 or 2
	client := core.Keep(s, key, func() *mqttClient { return NewMQTTClient(key) })
	log.Debug(core.Content("%s: calling receiver", m.Name()))
	return "", client.Publish(payload)
}
