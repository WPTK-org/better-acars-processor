package main

import (
	"errors"
	"fmt"
)

// Send calls every configured receiver; one failing does not stop the others.
func (r ReceiverStep) Send(m APMessage) error {
	receivers := []Receiver{
		r.Discord,
		r.NewRelic,
		r.Webhook,
		r.Mastodon,
	}
	var errs []error
	for _, a := range receivers {
		if !a.Configured() {
			continue
		}
		if err := a.Send(m); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", a.Name(), err))
		}
	}
	return errors.Join(errs...)
}
