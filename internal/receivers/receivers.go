package main

import (
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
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
	path := Settings.PublicKillSwitchFile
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
	airframes := slices.ContainsFunc(annotateSteps(), func(step AnnotateStep) bool {
		a := step.Airframes
		return a.Enabled && !a.AllowPublicRepost
	})
	maps.DeleteFunc(public, func(field string, _ any) bool {
		return airframes && strings.HasPrefix(field, AirframesAnnotator{}.Name()+".")
	})
	return public
}

type ReceiverStep struct {
	// Send messages through an Apprise API server, which can notify many services.
	Apprise AppriseReceiver
	// Post messages on Bluesky.
	Bluesky BlueskyReceiver
	// Send messages to a Discord channel using a webhook created from that channel.
	Discord DiscordReceiver
	// Pass each message on, as the decoder wrote it, over TCP or UDP.
	Forward ForwardReceiver
	// Append messages to a JSON Lines file.
	JSONLines JSONLinesReceiver
	// Post messages in a Matrix room.
	Matrix MatrixReceiver
	// Publish messages to an MQTT broker, and announce them to Home Assistant.
	MQTT MQTTReceiver
	// Create posts with messages using Mastodon.
	Mastodon MastodonReceiver
	// Send messages to NewRelic as a custom event type.
	NewRelic NewRelicReceiver
	// Post messages in a Telegram chat through a bot.
	Telegram TelegramReceiver
	// Generic webhook receiver. Please read README for how to use custom payloads.
	Webhook WebHookReceiver
}
