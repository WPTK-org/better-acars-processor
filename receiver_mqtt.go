package main

import (
	"cmp"
	"context"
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
	"sync/atomic"
	"time"

	"github.com/at-wat/mqtt-go"
	log "github.com/sirupsen/logrus"
)

type MQTTReceiver struct {
	PublicPosting
	PublicationDelay
	// The broker, which must speak MQTT 3.1.1. Use mqtt:// or, for TLS, mqtts://, with the port.
	Broker string `jsonschema:"required,example=mqtt://broker:1883" default:"mqtt://broker:1883"`
	// User name, if the broker asks for one.
	Username string `json:",omitempty"`
	// Password that goes with Username. MQTT 3.1.1 has no password without one.
	Password string `json:",omitempty"`
	// The client ID to connect with. Unset makes a new one at each start.
	ClientID string `json:",omitempty"`
	// Messages are published as JSON to <TopicPrefix>/message, and <TopicPrefix>/status holds online or offline.
	TopicPrefix string `json:",omitempty" jsonschema:"default=better-acars-processor" default:"better-acars-processor"`
	// MQTT quality of service: 0, 1 or 2.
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
	mqttRetryFirst = time.Second
	mqttRetryMost  = 30 * time.Second
)

var (
	mqttSchemes    = []string{"mqtt", "tcp", "mqtts", "tls", "ssl", "ws", "wss"}
	notInDiscovery = regexp.MustCompile(`[^A-Za-z0-9_-]`)
)

func (m MQTTReceiver) Name() string {
	return reflect.TypeOf(m).Name()
}

func (m MQTTReceiver) info() moduleInfo {
	info := moduleInfo{block: "MQTT", required: []string{"Broker"}}
	problem := func(format string, args ...any) {
		info.problems = append(info.problems, fmt.Errorf(info.block+": "+format, args...))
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

func (m *MQTTReceiver) secrets() []secretSetting {
	return []secretSetting{{"Broker", &m.Broker}, {"Password", &m.Password}}
}

func (m MQTTReceiver) Configured() bool {
	return m.Broker != ""
}

// mqttKey is one connection: the settings it is made from.
type mqttKey struct {
	broker, username, password, clientID, prefix string
	qos                                          byte
	homeAssistant                                bool
}

// mqttClient is a connection to a broker, made at the first send and made again
// whenever it is lost.
type mqttClient struct {
	key    mqttKey
	lock   sync.Mutex
	closed bool
	// Set once connecting has started: cancel stops it and done says it has.
	cancel context.CancelFunc
	done   chan struct{}
	// The latest connection, and a channel that is closed while it is
	// announced and in use.
	conn *mqtt.BaseClient
	up   chan struct{}
	// Announcements made because Home Assistant started.
	births sync.WaitGroup
	// Why the last attempt to connect failed.
	failure atomic.Pointer[error]
}

func newMQTTClient(key mqttKey) *mqttClient {
	if key.clientID == "" {
		key.clientID = fmt.Sprintf("%s-%08x", mqttDefaultPrefix, rand.Uint32())
	}
	return &mqttClient{key: key, up: make(chan struct{})}
}

// start starts connecting, if that has not been done.
func (c *mqttClient) start() error {
	c.lock.Lock()
	defer c.lock.Unlock()
	if c.closed {
		return errors.New("stopping")
	}
	if c.done == nil {
		// Not shutdownContext: the goodbye is sent after that is cancelled.
		ctx, cancel := context.WithCancel(context.Background())
		c.cancel, c.done = cancel, make(chan struct{})
		go c.run(ctx)
	}
	return nil
}

// run keeps a connection to the broker until ctx is cancelled. The last one is
// left open for Close.
func (c *mqttClient) run(ctx context.Context) {
	defer close(c.done)
	wait := mqttRetryFirst
	for ctx.Err() == nil {
		conn, err := c.connect(ctx)
		if err != nil {
			err = redactError(err)
			c.failure.Store(&err)
			log.Debug(Aside("MQTT: unable to connect: %s", err))
		} else {
			wait = mqttRetryFirst
			c.failure.Store(nil)
			c.lock.Lock()
			c.conn = conn
			close(c.up)
			c.lock.Unlock()
			watchMQTT(ctx, conn)
			if ctx.Err() != nil {
				return
			}
			c.lock.Lock()
			c.up = make(chan struct{})
			c.lock.Unlock()
			log.Debug(Aside("MQTT: connection lost"))
		}
		select {
		case <-ctx.Done():
		case <-time.After(wait):
		}
		wait = min(2*wait, mqttRetryMost)
	}
}

// deadlineConn gives up on a write that the broker does not take, which would
// otherwise hold up every send after it. The deadline is cleared again, as a
// websocket writes pongs of its own. A write that fails may have sent half a
// packet, after which the broker reads nothing, so it closes the connection.
type deadlineConn struct{ net.Conn }

func (d deadlineConn) Write(b []byte) (int, error) {
	if err := d.SetWriteDeadline(time.Now().Add(dialTimeout)); err != nil {
		return 0, err
	}
	n, err := d.Conn.Write(b)
	if err != nil {
		_ = d.Conn.Close()
		return n, err
	}
	return n, d.SetWriteDeadline(time.Time{})
}

// connect makes one connection and announces it.
func (c *mqttClient) connect(ctx context.Context) (*mqtt.BaseClient, error) {
	ctx, cancel := context.WithTimeout(ctx, dialTimeout)
	defer cancel()
	// shortcut: the library takes no context for the websocket handshake, so a
	// ws broker that accepts and then says nothing holds this up; dial the
	// websocket ourselves if that is ever seen.
	conn, err := mqtt.DialContext(ctx, c.key.broker)
	if err != nil {
		return nil, err
	}
	if n, ok := conn.Transport.(net.Conn); ok {
		conn.Transport = deadlineConn{n}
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
		return nil, err
	}

	announce, done := context.WithTimeout(ctx, mqttAnnounceTimeout)
	defer done()
	if c.key.homeAssistant {
		if _, err := conn.Subscribe(announce, mqtt.Subscription{Topic: homeAssistantStatus}); err != nil {
			log.Warn(Attention("MQTT: unable to subscribe to %s: %s", homeAssistantStatus, err))
		}
	}
	c.announce(announce, conn)
	return conn, nil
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
			ping, cancel := context.WithTimeout(ctx, dialTimeout)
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
	return &mqtt.Message{Topic: c.key.prefix + "/status", Payload: []byte(state), QoS: mqtt.QoS(c.key.qos), Retain: true}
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
			log.Warn(Attention("MQTT: unable to publish to %s: %s", message.Topic, err))
		}
	}
}

// discovery describes an event entity to Home Assistant. The template adds the
// event type, so that the published message stays as it is.
func (c *mqttClient) discovery() *mqtt.Message {
	id := notInDiscovery.ReplaceAllString(c.key.prefix, "_")
	// Only texts, which always marshal.
	payload, _ := json.Marshal(map[string]any{
		"name":               "Message",
		"unique_id":          id + "_message",
		"state_topic":        c.key.prefix + "/message",
		"event_types":        []string{"message"},
		"value_template":     "{{ dict(value_json, event_type='message') | to_json }}",
		"availability_topic": c.key.prefix + "/status",
		"device":             map[string]any{"identifiers": []string{id}, "name": c.key.prefix},
	})
	return &mqtt.Message{Topic: homeAssistantPrefix + "/event/" + id + "/config", Payload: payload, QoS: mqtt.QoS(c.key.qos)}
}

// connection waits for a connection that has been announced.
func (c *mqttClient) connection(ctx context.Context) (*mqtt.BaseClient, error) {
	if err := c.start(); err != nil {
		return nil, err
	}
	c.lock.Lock()
	up := c.up
	c.lock.Unlock()
	select {
	case <-up:
	case <-ctx.Done():
		if failure := c.failure.Load(); failure != nil {
			return nil, *failure
		}
		return nil, ctx.Err()
	}
	c.lock.Lock()
	defer c.lock.Unlock()
	return c.conn, nil
}

func (c *mqttClient) publish(payload []byte) error {
	ctx, cancel := context.WithTimeout(shutdownContext, dialTimeout)
	defer cancel()
	conn, err := c.connection(ctx)
	if err != nil {
		// Nothing was sent.
		return &RetriableError{Err: fmt.Errorf("not connected to the MQTT broker: %w", err)}
	}
	return conn.Publish(ctx, &mqtt.Message{Topic: c.key.prefix + "/message", Payload: payload, QoS: mqtt.QoS(c.key.qos)})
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
	<-conn.Done()
	return err
}

func (m MQTTReceiver) Send(s *store, d Delivery) (string, error) {
	payload, err := json.Marshal(d.Message)
	if err != nil {
		return "", err
	}
	key := mqttKey{m.Broker, m.Username, m.Password, m.ClientID, cmp.Or(m.TopicPrefix, mqttDefaultPrefix), byte(m.QoS), m.HomeAssistant}
	client := keep(s, key, func() *mqttClient { return newMQTTClient(key) })
	log.Debug(Content("%s: calling receiver", m.Name()))
	return "", client.publish(payload)
}
