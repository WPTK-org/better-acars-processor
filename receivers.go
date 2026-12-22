package main

import (
	"errors"
	"fmt"
	"slices"
)

// The receivers, in the order they are called. A new one is added here.
func (r *ReceiverStep) modules() []Receiver {
	return []Receiver{&r.Discord, &r.NewRelic, &r.Webhook, &r.Mastodon}
}

// Send calls every configured receiver; one failing does not stop the others.
func (r ReceiverStep) Send(s *store, m APMessage) error {
	receivers := r.modules()
	// Messages get here after the filters, so this is where photos are looked up.
	if slices.ContainsFunc(receivers, Receiver.Configured) {
		addPhotoLinks(s, m)
	}
	var errs []error
	for _, a := range receivers {
		if !a.Configured() {
			continue
		}
		_, discord := a.(*DiscordReceiver)
		if err := sendWithRetry(discord, func() error { return a.Send(s, m) }); err != nil {
			sendFailures.add(a.Name())
			errs = append(errs, fmt.Errorf("%s: %w", a.Name(), err))
		} else {
			sentTo.add(a.Name())
		}
	}
	return errors.Join(errs...)
}
