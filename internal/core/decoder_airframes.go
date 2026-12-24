package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/decoder"

	"github.com/dlclark/regexp2/v2"
	"github.com/grafana/sobek"
)

const (
	// A decode that takes longer is stopped. The slowest real one measured
	// needs a fraction of it.
	decodeTimeLimit = time.Second
	// Longer than any ACARS message, joined or not. The engine cannot stop its
	// own built-in functions, so this bounds what they are given.
	DecodeMaxInput = 16 << 10
	decodeMaxStack = 2000
)

// The engine's regular expressions backtrack, and its interrupt does not stop
// one. This is read when a pattern is compiled, so it is set before any is.
func init() {
	regexp2.DefaultMatchTimeout = 100 * time.Millisecond
}

// AirframesResult is the part of the decoder's answer that is used.
type AirframesResult struct {
	Decoded bool `json:"decoded"`
	// Why it is not decoded: no part of the decoder knows it, or one failed.
	Error   string `json:"error"`
	Decoder struct {
		Name  string `json:"name"`
		Level string `json:"decodeLevel"`
	} `json:"decoder"`
	Formatted struct {
		Description string          `json:"description"`
		Items       []AirframesItem `json:"items"`
	} `json:"formatted"`
	// Values of any type, as each plugin sets them.
	Raw map[string]any `json:"raw"`
}

// AirframesItem is one line of the decoder's words for a message.
type AirframesItem struct {
	Type  string `json:"type"`
	Label string `json:"label"`
	Value any    `json:"value"`
}

// airframesDecoder is one engine. It is not safe for two goroutines at once,
// which mu sees to.
type airframesDecoder struct {
	mu     sync.Mutex
	Vm     *sobek.Runtime
	decode sobek.Callable
}

// NewAirframesDecoder loads source, which is the bundle except in tests.
func NewAirframesDecoder(source string) (*airframesDecoder, error) {
	vm := sobek.New()
	vm.SetMaxCallStackSize(decodeMaxStack)
	for name, function := range map[string]func(string) int{"hostCrcSdlcRev": CRCSDLCReversed, "hostCrcGenibus": CRCGenibus} {
		if err := vm.Set(name, function); err != nil {
			return nil, err
		}
	}
	if _, err := vm.RunScript("prelude.js", decoder.Prelude); err != nil {
		return nil, err
	}
	if _, err := vm.RunScript("bundle.js", source); err != nil {
		return nil, err
	}
	decode, ok := sobek.AssertFunction(vm.Get("decodeMessage"))
	if !ok {
		return nil, errors.New("decodeMessage is missing from the bundle")
	}
	return &airframesDecoder{Vm: vm, decode: decode}, nil
}

// Call returns the decoder's answer as JSON.
func (d *airframesDecoder) Call(label, text string) (string, error) {
	if len(label)+len(text) > DecodeMaxInput {
		return "", fmt.Errorf("message of %d bytes is too long to decode", len(text))
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	fired := make(chan struct{})
	timer := time.AfterFunc(decodeTimeLimit, func() {
		d.Vm.Interrupt("the decoder took too long")
		close(fired)
	})
	// Also when the decoder panics.
	defer func() {
		if !timer.Stop() {
			// Wait for the interrupt, so that it cannot stop the next call.
			<-fired
			d.Vm.ClearInterrupt()
		}
	}()
	value, err := d.decode(sobek.Undefined(), d.Vm.ToValue(label), d.Vm.ToValue(text))
	if err != nil {
		return "", err
	}
	return value.String(), nil
}

// Loaded at the first message, which takes a few hundred milliseconds.
var Airframes = sync.OnceValues(func() (*airframesDecoder, error) {
	return NewAirframesDecoder(decoder.Bundle)
})

// decodeAirframes asks the Airframes decoder about one message.
func decodeAirframes(label, text string) (result AirframesResult, err error) {
	decoder, err := Airframes()
	if err != nil {
		return result, fmt.Errorf("unable to load the decoder: %w", err)
	}
	answer, err := decoder.Call(label, text)
	if err != nil {
		return result, err
	}
	err = json.Unmarshal([]byte(answer), &result)
	return result, err
}
