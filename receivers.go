package main

import (
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"

	log "github.com/sirupsen/logrus"
)

// The receivers, in the order they are called. A new one is added here.
func (r *ReceiverStep) modules() []Receiver {
	return []Receiver{&r.Apprise, &r.Bluesky, &r.Discord, &r.Forward, &r.JSONLines, &r.Matrix, &r.MQTT, &r.NewRelic, &r.Telegram, &r.Webhook, &r.Mastodon}
}

// Send calls every configured receiver; one failing does not stop the others.
func (r ReceiverStep) Send(s *store, d Delivery) error {
	receivers := r.modules()
	// Messages get here after the filters, so this is where photos are looked up.
	// A redacted message has nothing to look one up by, and a hash in place of
	// a tail code must not be asked about.
	if !d.anonymised && slices.ContainsFunc(receivers, Receiver.Configured) {
		addPhotoLinks(s, d.Message)
	}
	var errs []error
	for _, a := range receivers {
		if !a.Configured() {
			continue
		}
		// Loading the config checks Delay.
		if wait, _ := a.delay(); wait > 0 {
			// The switch is checked again when the send is due. On already, the
			// message must not come round again at the next start either.
			if a.isPublic() && killSwitchOn() {
				d.skip()
			}
			hold(s, a, d, wait)
		} else if err := sendTo(s, a, d); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", a.Name(), err))
		}
	}
	return errors.Join(errs...)
}

// skip notes that the kill switch kept the message from a receiver.
func (d Delivery) skip() {
	if d.skipped != nil {
		*d.skipped = true
	}
}

// Sends the kill switch stopped.
var killedSends atomic.Uint64

// killSwitchOn tells whether the file that stops public posts is there. A path
// that cannot be checked counts as there.
func killSwitchOn() bool {
	path := config.ACARSProcessorSettings.PublicKillSwitchFile
	if path == "" {
		return false
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(filepath.Dir(configFilePath), path)
	}
	return exists(path)
}

// sendTo sends to one receiver, now. Every send goes through it.
func sendTo(s *store, a Receiver, d Delivery) error {
	if a.isPublic() {
		// The config check sees to this; sending would not be undone.
		if a.unredactedPublic() && (!d.redacted || !redactable(a)) {
			log.Error(Attention("%s is Public and the message was not redacted, not sent", a.Name()))
			return nil
		}
		// With AllowUnredactedPublic the line as received is what was agreed to.
		if d.redacted && a.unredactedPublic() {
			d.Raw = nil
		}
		d.Message = forPublic(d.Message)
	}
	var repeatable bool
	switch a.(type) {
	// A rare double post to Discord is better than a lost message, and Matrix
	// posts a repeated send once.
	case *DiscordReceiver, *MatrixReceiver:
		repeatable = true
	}
	var postID string
	var killed bool
	err := sendWithRetry(repeatable, d.stop, func() (err error) {
		// Here, so that it also stops a retry and a send that was held back.
		if a.isPublic() && killSwitchOn() {
			killed = true
			d.skip()
			log.Warn(Attention("%s: the public kill switch is on, not sent (%d skipped so far)", a.Name(), killedSends.Add(1)))
			return nil
		}
		postID, err = a.Send(s, d)
		return err
	})
	// Counted here, so that a send that was held back counts too.
	switch {
	case err != nil:
		sendFailures.add(a.Name())
	case !killed:
		sentTo.add(a.Name())
	}
	if _, ok := a.(Deleter); ok && err == nil && postID != "" {
		log.Info(Content("posted, take it down with -takedown "), Note("%s/%s/%s", stepName(d.Step), a.info().block, postID))
	}
	return err
}

// forPublic is a copy of the message as a receiver that anyone can read may have
// it. It has no looked-up route: adsbdb does not allow its routes to be
// published, and Airframes' are kept back too, as is its CPDLC instruction. The
// rest of what Airframes said is left out unless every Airframes annotator allows
// posting it again.
func forPublic(m APMessage) APMessage {
	public := withoutRoute(m)
	airframes := slices.ContainsFunc(config.Steps, func(step ProcessingStep) bool {
		a := step.Annotate.Airframes
		return a.Enabled && !a.AllowPublicRepost
	})
	maps.DeleteFunc(public, func(field string, _ any) bool {
		return strings.HasPrefix(field, "ADSBdbAnnotator.Route.") ||
			airframes && strings.HasPrefix(field, AirframesAnnotator{}.Name()+".")
	})
	return public
}

// takedown deletes the post a reference from the log names:
// <step>/<receiver>/<post ID>, or digest/<receiver>/<post ID>.
func takedown(s *store, ref string) error {
	// A post ID may hold slashes of its own.
	parts := strings.SplitN(ref, "/", 3)
	if len(parts) != 3 || parts[2] == "" {
		return fmt.Errorf("%q is not a takedown reference such as 1/Discord/123", ref)
	}
	send, where := config.Digest.Send, "the digest"
	if parts[0] != stepName(digestStep) {
		step, err := strconv.Atoi(parts[0])
		if err != nil || step < 1 || step > len(config.Steps) {
			return fmt.Errorf("the config has no step %q", parts[0])
		}
		send, where = config.Steps[step-1].Send, "step "+parts[0]
	}
	for _, a := range send.modules() {
		if a.info().block != parts[1] {
			continue
		}
		deleter, ok := a.(Deleter)
		if !ok {
			return fmt.Errorf("%s posts cannot be taken down", parts[1])
		}
		if !a.Configured() {
			return fmt.Errorf("%s has no %s receiver", where, parts[1])
		}
		// Deleting twice does no harm, so it is retried as Discord sends are.
		return sendWithRetry(true, nil, func() error { return deleter.Delete(s, parts[2]) })
	}
	return fmt.Errorf("there is no receiver %q", parts[1])
}
