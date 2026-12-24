package receivers

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"sync"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/newrelic/newrelic-telemetry-sdk-go/telemetry"
	log "github.com/sirupsen/logrus"
)

const ACARSCustomEventType = "CustomACARS"

// New Relic drops an event with a longer text or more attributes, and says
// nothing: its answer is the one it gives for an event it keeps.
const (
	newRelicText   = 4096
	newRelicFields = 253
)

// Extra harvester options, set by tests.
var NewRelicOptions []func(*telemetry.Config)

type newRelicKey struct{}

// harvesters holds the telemetry clients, one per API key, made on first use.
type harvesters struct {
	// One send at a time, so that a failure belongs to the event being sent.
	lock  sync.Mutex
	byKey map[string]*telemetry.Harvester
	// Of the send in progress.
	err  error
	stop context.CancelFunc
}

func newHarvesters() *harvesters {
	return &harvesters{byKey: map[string]*telemetry.Harvester{}}
}

type NewRelicReceiver struct {
	core.PublicPosting
	core.PublicationDelay
	// API License key to use New Relic.
	APIKey string `jsonschema:"required" default:"api_key" secret:"true"`
	// Name for the custom event type to create (example if set to "MyCustomACARSEvents": `FROM MyCustomACARSEvents SELECT count(timestamp)`). If not provided, it will be `CustomACARS`.
	CustomEventType string `default:"CustomACARS"`
}

// Must satisfy Receiver interface
func (n NewRelicReceiver) Name() string {
	return reflect.TypeOf(n).Name()
}

// Must satisfy Receiver interface
func (n NewRelicReceiver) Send(s *core.Store, d core.Delivery) (postID string, err error) {
	if n.APIKey == "" {
		return "", errors.New("no New Relic API key specified")
	}

	pool := core.Keep(s, newRelicKey{}, newHarvesters)
	pool.lock.Lock()
	defer pool.lock.Unlock()

	// Create a new harvester for sending telemetry data.
	harvester := pool.byKey[n.APIKey]
	if harvester == nil {
		options := []func(*telemetry.Config){
			telemetry.ConfigAPIKey(n.APIKey),
			// No background harvest: it ignored the shutdown context and could
			// take the event before HarvestNow did.
			telemetry.ConfigHarvestPeriod(0),
			func(c *telemetry.Config) {
				client := *core.HTTPClient
				client.Transport = newRelicTransport{pool}
				c.Client = &client
				// For a failure that never reaches the transport.
				c.ErrorLogger = func(fields map[string]interface{}) {
					if pool.err == nil {
						pool.err = fmt.Errorf("sending to New Relic: %s", core.URLInText.ReplaceAllString(fmt.Sprint(fields), "$1$2"))
					}
				}
			},
		}
		harvester, err = telemetry.NewHarvester(append(options, NewRelicOptions...)...)
		if err != nil {
			return "", fmt.Errorf("Error creating harvester: %w", err) //nolint:staticcheck // the text is what users see
		}
		pool.byKey[n.APIKey] = harvester
	}

	// Allow overriding the custom event type if set
	eventType := ACARSCustomEventType
	if n.CustomEventType != "" {
		eventType = n.CustomEventType
	}

	if len(d.Message) > newRelicFields {
		log.Warn(core.Attention("%s: the message has %d fields and New Relic takes %d, so it will drop the event", n.Name(), len(d.Message), newRelicFields))
	}
	event := telemetry.Event{
		EventType:  eventType,
		Attributes: core.MapText(d.Message, func(text string) string { return core.Trunc(newRelicText, text) }),
	}

	// Record the custom event.
	err = harvester.RecordEvent(event)
	if err != nil {
		return "", err
	}

	// Flush events to New Relic. HarvestNow sends any recorded events immediately.
	log.Debug(core.Content("%s: calling receiver", n.Name()))
	// Longer than dialTimeout. The SDK's own HarvestTimeout is 15 seconds too.
	ctx, cancel := context.WithTimeout(core.WithSendRef(core.Shutdown(), d.Ref), core.HTTPTimeout)
	defer cancel()
	pool.err, pool.stop = nil, cancel
	harvester.HarvestNow(ctx)

	if pool.err != nil {
		return "", pool.err
	}
	return "", ctx.Err()
}

// newRelicTransport keeps why a harvest failed, and stops the harvest there, so
// that the retries are ours and not also the SDK's.
type newRelicTransport struct{ pool *harvesters }

func (t newRelicTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := core.BaseTransport().RoundTrip(req)
	if err == nil {
		core.NoteReplyStatus(req.Context(), resp.StatusCode)
	}
	failed := err
	if err == nil && resp.StatusCode > 299 {
		failed = &core.StatusError{Method: req.Method, Host: req.URL.Host, Code: resp.StatusCode, RetryAfter: core.RetryAfterHeader(resp.Header)}
	}
	if failed != nil {
		if t.pool.err == nil {
			t.pool.err = fmt.Errorf("sending to New Relic: %w", failed)
		}
		t.pool.stop()
	}
	return resp, err
}

func (n NewRelicReceiver) Info() core.ModuleInfo {
	return core.ModuleInfo{Block: "NewRelic", Required: []string{"APIKey"}}
}

func (n *NewRelicReceiver) Secrets() []core.SecretSetting {
	return []core.SecretSetting{{Name: "APIKey", Value: &n.APIKey}}
}

func (f NewRelicReceiver) Configured() bool {
	return f.APIKey != ""
}
