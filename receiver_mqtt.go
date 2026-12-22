package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/url"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/eclipse/paho.golang/autopaho"
	"github.com/eclipse/paho.golang/paho"
	log "github.com/sirupsen/logrus"
)

type MQTTReceiver struct {
	PublicPosting
	PublicationDelay
	// The broker, which must speak MQTT 5 (Mosquitto 1.6 or later does). Use mqtt:// or, for TLS, mqtts://, with the port.
	Broker string `jsonschema:"required,example=mqtt://broker:1883" default:"mqtt://broker:1883"`
	// User name, if the broker asks for one.
	Username string `json:",omitempty"`
	// Password that goes with Username.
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
		}
	}
	if p := m.TopicPrefix; strings.ContainsAny(p, "+#") || strings.HasSuffix(p, "/") {
		problem("TopicPrefix %q may not hold + or #, or end in /", p)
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

// mqttClient is a connection to a broker, made at the first send. autopaho
// makes it again whenever it is lost.
type mqttClient struct {
	key    mqttKey
	lock   sync.Mutex
	conn   *autopaho.ConnectionManager
	cancel context.CancelFunc
	closed bool
	// Closed once the first connection has been announced.
	announced chan struct{}
	once      sync.Once
	// Announcements made because Home Assistant started.
	births sync.WaitGroup
	// Why the last attempt to connect failed.
	failure atomic.Pointer[error]
}

type mqttPublisher func(context.Context, *paho.Publish) (*paho.PublishResponse, error)

// connection starts connecting, if that has not been done.
func (c *mqttClient) connection() (*autopaho.ConnectionManager, error) {
	c.lock.Lock()
	defer c.lock.Unlock()
	if c.closed {
		return nil, errors.New("stopping")
	}
	if c.conn != nil {
		return c.conn, nil
	}
	broker, err := url.Parse(c.key.broker)
	if err != nil {
		return nil, errors.New("invalid broker address")
	}
	clientID := c.key.clientID
	if clientID == "" {
		clientID = fmt.Sprintf("%s-%08x", mqttDefaultPrefix, rand.Uint32())
	}
	cfg := autopaho.ClientConfig{
		ServerUrls:                    []*url.URL{broker},
		KeepAlive:                     30,
		CleanStartOnInitialConnection: true,
		ConnectTimeout:                dialTimeout,
		ConnectUsername:               c.key.username,
		ConnectPassword:               []byte(c.key.password),
		WillMessage:                   c.status("offline"),
		OnConnectionUp:                c.up,
		OnConnectError: func(err error) {
			err = redactError(err)
			c.failure.Store(&err)
			log.Debug(Aside("MQTT: unable to connect: %s", err))
		},
		ClientConfig: paho.ClientConfig{ClientID: clientID},
	}
	if c.key.homeAssistant {
		cfg.OnPublishReceived = []func(paho.PublishReceived) (bool, error){c.received}
	}
	// Not shutdownContext: the goodbye is sent after that is cancelled.
	ctx, cancel := context.WithCancel(context.Background())
	conn, err := autopaho.NewConnection(ctx, cfg)
	if err != nil {
		cancel()
		return nil, err
	}
	c.conn, c.cancel = conn, cancel
	return conn, nil
}

// status is the retained message that says whether we are there.
func (c *mqttClient) status(state string) *paho.WillMessage {
	return &paho.WillMessage{Topic: c.key.prefix + "/status", Payload: []byte(state), QoS: c.key.qos, Retain: true}
}

// up announces a connection that has just come up.
func (c *mqttClient) up(conn *autopaho.ConnectionManager, _ *paho.Connack) {
	defer c.once.Do(func() { close(c.announced) })
	ctx, cancel := context.WithTimeout(context.Background(), mqttAnnounceTimeout)
	defer cancel()
	if c.key.homeAssistant {
		if _, err := conn.Subscribe(ctx, &paho.Subscribe{Subscriptions: []paho.SubscribeOptions{{Topic: homeAssistantStatus}}}); err != nil {
			log.Warn(Attention("MQTT: unable to subscribe to %s: %s", homeAssistantStatus, err))
		}
	}
	c.announce(ctx, conn.Publish)
}

// received announces again when Home Assistant says it has started.
func (c *mqttClient) received(r paho.PublishReceived) (bool, error) {
	if r.Packet.Topic != homeAssistantStatus || string(r.Packet.Payload) != "online" {
		return false, nil
	}
	c.lock.Lock()
	defer c.lock.Unlock()
	if !c.closed {
		// Not here: publishing waits for a reply, which this would hold up.
		c.births.Go(func() {
			ctx, cancel := context.WithTimeout(context.Background(), mqttAnnounceTimeout)
			defer cancel()
			c.announce(ctx, r.Client.Publish)
		})
	}
	return true, nil
}

// announce publishes the discovery message, if asked for, and that we are on
// line.
func (c *mqttClient) announce(ctx context.Context, publish mqttPublisher) {
	var messages []*paho.Publish
	if c.key.homeAssistant {
		messages = append(messages, c.discovery())
	}
	online := c.status("online")
	messages = append(messages, &paho.Publish{Topic: online.Topic, Payload: online.Payload, QoS: online.QoS, Retain: online.Retain})
	for _, message := range messages {
		if _, err := publish(ctx, message); err != nil {
			log.Warn(Attention("MQTT: unable to publish to %s: %s", message.Topic, err))
		}
	}
}

// discovery describes an event entity to Home Assistant. The template adds the
// event type, so that the published message stays as it is.
func (c *mqttClient) discovery() *paho.Publish {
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
	return &paho.Publish{Topic: homeAssistantPrefix + "/event/" + id + "/config", Payload: payload, QoS: c.key.qos}
}

func (c *mqttClient) publish(payload []byte) error {
	conn, err := c.connection()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(shutdownContext, dialTimeout)
	defer cancel()
	err = conn.AwaitConnection(ctx)
	if err == nil {
		select {
		case <-c.announced:
		case <-ctx.Done():
			err = ctx.Err()
		}
	}
	if err != nil {
		if failure := c.failure.Load(); failure != nil {
			err = *failure
		}
		// Nothing was sent.
		return &RetriableError{Err: fmt.Errorf("not connected to the MQTT broker: %w", err)}
	}
	_, err = conn.Publish(ctx, &paho.Publish{Topic: c.key.prefix + "/message", Payload: payload, QoS: c.key.qos})
	return err
}

// Close says goodbye and disconnects.
func (c *mqttClient) Close() error {
	c.lock.Lock()
	c.closed = true
	conn, cancel := c.conn, c.cancel
	c.lock.Unlock()
	if conn == nil {
		return nil
	}
	defer cancel()
	c.births.Wait()
	ctx, done := context.WithTimeout(context.Background(), mqttAnnounceTimeout)
	defer done()
	offline := c.status("offline")
	// A clean disconnect drops the Last Will, so say it ourselves. Without a
	// connection the broker has published the will already.
	_, err := conn.Publish(ctx, &paho.Publish{Topic: offline.Topic, Payload: offline.Payload, QoS: offline.QoS, Retain: offline.Retain})
	if errors.Is(err, autopaho.ConnectionDownError) {
		err = nil
	}
	return errors.Join(err, conn.Disconnect(ctx))
}

func (m MQTTReceiver) Send(s *store, d Delivery) (string, error) {
	payload, err := json.Marshal(d.Message)
	if err != nil {
		return "", err
	}
	key := mqttKey{m.Broker, m.Username, m.Password, m.ClientID, cmp.Or(m.TopicPrefix, mqttDefaultPrefix), byte(m.QoS), m.HomeAssistant}
	client := keep(s, key, func() *mqttClient { return &mqttClient{key: key, announced: make(chan struct{})} })
	log.Debug(Content("%s: calling receiver", m.Name()))
	return "", client.publish(payload)
}
