package main

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"sync"
	"time"

	"github.com/newrelic/newrelic-telemetry-sdk-go/telemetry"
	log "github.com/sirupsen/logrus"
)

const ACARSCustomEventType = "CustomACARS"

var (
	// One harvester per API key, made on first use.
	harvesters = map[string]*telemetry.Harvester{}
	// One send at a time, so that a failure belongs to the event being sent.
	harvesterLock sync.Mutex
	harvestError  error
	// Extra harvester options, set by tests.
	newRelicOptions []func(*telemetry.Config)
)

type NewRelicReceiver struct {
	Module   `json:"-"`
	Receiver `json:"-"`
	PublicPosting
	// API License key to use New Relic.
	APIKey string `jsonschema:"required" default:"api_key"`
	// Name for the custom event type to create (example if set to "MyCustomACARSEvents": `FROM MyCustomACARSEvents SELECT count(timestamp)`). If not provided, it will be `CustomACARS`.
	CustomEventType string `default:"CustomACARS"`
}

// Must satisfy Receiver interface
func (n NewRelicReceiver) Name() string {
	return reflect.TypeOf(n).Name()
}

// Must satisfy Receiver interface
func (n NewRelicReceiver) Send(a APMessage) (err error) {
	if n.APIKey == "" {
		return errors.New("New Relic API key not specified")
	}

	harvesterLock.Lock()
	defer harvesterLock.Unlock()

	// Create a new harvester for sending telemetry data.
	harvester := harvesters[n.APIKey]
	if harvester == nil {
		options := []func(*telemetry.Config){
			telemetry.ConfigAPIKey(n.APIKey),
			// No background harvest: it ignored the shutdown context and could
			// take the event before HarvestNow did.
			telemetry.ConfigHarvestPeriod(0),
			func(c *telemetry.Config) {
				c.Client = httpClient
				// The SDK only reports the outcome of a call to its loggers.
				c.ErrorLogger = func(fields map[string]interface{}) {
					if harvestError == nil {
						harvestError = fmt.Errorf("sending to New Relic: %s", urlInText.ReplaceAllString(fmt.Sprint(fields), "$1$2"))
					}
				}
				c.DebugLogger = func(fields map[string]interface{}) {
					if fields["event"] == "data post response" {
						harvestError = nil // a retry succeeded
					}
				}
			},
		}
		harvester, err = telemetry.NewHarvester(append(options, newRelicOptions...)...)
		if err != nil {
			return fmt.Errorf("Error creating harvester: %w", err)
		}
		harvesters[n.APIKey] = harvester
	}

	// Allow overriding the custom event type if set
	eventType := ACARSCustomEventType
	if n.CustomEventType != "" {
		eventType = n.CustomEventType
	}

	event := telemetry.Event{
		EventType:  eventType,
		Attributes: a,
	}

	// Record the custom event.
	err = harvester.RecordEvent(event)
	if err != nil {
		return err
	}

	// Flush events to New Relic. HarvestNow sends any recorded events immediately.
	log.Debug(Content("%s: calling receiver", n.Name()))
	ctx, cancel := context.WithTimeout(shutdownContext, 10*time.Second)
	defer cancel()
	harvestError = nil
	harvester.HarvestNow(ctx)

	return errors.Join(harvestError, ctx.Err())
}

func (f NewRelicReceiver) Configured() bool {
	return f.APIKey != ""
}

func (f NewRelicReceiver) GetDefaultFields() (s []string) {
	for f := range FormatAsAPMessage(NewRelicReceiver{}, "NewRelicReceiver") {
		s = append(s, f)
	}
	sort.Strings(s)
	return s
}
