package main

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/dlclark/regexp2/v2"
	"github.com/grafana/sobek"
)

// The Airframes decoder (MIT), run by a JavaScript engine written in Go.
// decoder/build.mjs makes the bundle.
var (
	//go:embed decoder/prelude.js
	decoderPrelude string
	//go:embed decoder/bundle.js
	decoderBundle string
)

const (
	// A decode that takes longer is stopped. The slowest real one measured
	// needs a fraction of it.
	decodeTimeLimit = time.Second
	// Longer than any ACARS message, joined or not. The engine cannot stop its
	// own built-in functions, so this bounds what they are given.
	decodeMaxInput = 16 << 10
	decodeMaxStack = 2000
)

// The engine's regular expressions backtrack, and its interrupt does not stop
// one. This is read when a pattern is compiled, so it is set before any is.
func init() {
	regexp2.DefaultMatchTimeout = 100 * time.Millisecond
}

// airframesResult is the part of the decoder's answer that is used.
type airframesResult struct {
	Decoded bool `json:"decoded"`
	Decoder struct {
		Name  string `json:"name"`
		Level string `json:"decodeLevel"`
	} `json:"decoder"`
	Formatted struct {
		Description string `json:"description"`
		Items       []struct {
			Type  string `json:"type"`
			Label string `json:"label"`
			Value any    `json:"value"`
		} `json:"items"`
	} `json:"formatted"`
	// Values of any type, as each plugin sets them.
	Raw map[string]any `json:"raw"`
}

// airframesDecoder is one engine. It is not safe for two goroutines at once,
// which mu sees to.
type airframesDecoder struct {
	mu     sync.Mutex
	vm     *sobek.Runtime
	decode sobek.Callable
}

// newAirframesDecoder loads source, which is the bundle except in tests.
func newAirframesDecoder(source string) (*airframesDecoder, error) {
	vm := sobek.New()
	vm.SetMaxCallStackSize(decodeMaxStack)
	for name, function := range map[string]func(string) int{"hostCrcSdlcRev": crcSDLCReversed, "hostCrcGenibus": crcGenibus} {
		if err := vm.Set(name, function); err != nil {
			return nil, err
		}
	}
	if _, err := vm.RunScript("prelude.js", decoderPrelude); err != nil {
		return nil, err
	}
	if _, err := vm.RunScript("bundle.js", source); err != nil {
		return nil, err
	}
	decode, ok := sobek.AssertFunction(vm.Get("decodeMessage"))
	if !ok {
		return nil, errors.New("decodeMessage is missing from the bundle")
	}
	return &airframesDecoder{vm: vm, decode: decode}, nil
}

// call returns the decoder's answer as JSON.
func (d *airframesDecoder) call(label, text string) (string, error) {
	if len(label)+len(text) > decodeMaxInput {
		return "", fmt.Errorf("message of %d bytes is too long to decode", len(text))
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	fired := make(chan struct{})
	timer := time.AfterFunc(decodeTimeLimit, func() {
		d.vm.Interrupt("the decoder took too long")
		close(fired)
	})
	value, err := d.decode(sobek.Undefined(), d.vm.ToValue(label), d.vm.ToValue(text))
	if !timer.Stop() {
		// Wait for the interrupt, so that it cannot stop the next call.
		<-fired
		d.vm.ClearInterrupt()
	}
	if err != nil {
		return "", err
	}
	return value.String(), nil
}

// Loaded at the first message, which takes a few hundred milliseconds.
var airframes = sync.OnceValues(func() (*airframesDecoder, error) {
	return newAirframesDecoder(decoderBundle)
})

// decodeAirframes asks the Airframes decoder about one message.
func decodeAirframes(label, text string) (result airframesResult, err error) {
	decoder, err := airframes()
	if err != nil {
		return result, fmt.Errorf("unable to load the decoder: %w", err)
	}
	answer, err := decoder.call(label, text)
	if err != nil {
		return result, err
	}
	err = json.Unmarshal([]byte(answer), &result)
	return result, err
}
