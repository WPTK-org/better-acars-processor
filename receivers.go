package main

import (
	"errors"
	"fmt"
	"slices"
)

// Send calls every configured receiver; one failing does not stop the others.
func (r ReceiverStep) Send(m APMessage) error {
	receivers := []Receiver{
		r.Discord,
		r.NewRelic,
		r.Webhook,
		r.Mastodon,
	}
	// Messages get here after the filters, so this is where photos are looked up.
	if slices.ContainsFunc(receivers, Receiver.Configured) {
		addPhotoLinks(m)
	}
	var errs []error
	for _, a := range receivers {
		if !a.Configured() {
			continue
		}
		_, discord := a.(DiscordReceiver)
		if err := sendWithRetry(discord, func() error { return a.Send(m) }); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", a.Name(), err))
		}
	}
	return errors.Join(errs...)
}
