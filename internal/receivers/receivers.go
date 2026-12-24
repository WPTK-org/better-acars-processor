package receivers

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/annotators"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	log "github.com/sirupsen/logrus"
)

// The receivers, in the order they are called. A new one is added here.
func (r *ReceiverStep) Modules() []core.Receiver {
	return []core.Receiver{&r.Apprise, &r.Bluesky, &r.Discord, &r.Forward, &r.JSONLines, &r.Matrix, &r.MQTT, &r.NewRelic, &r.Telegram, &r.Webhook, &r.Mastodon}
}

// Send calls every configured receiver; one failing does not stop the others.
func (r ReceiverStep) Send(s *core.Store, d core.Delivery) error {
	receivers := r.Modules()
	// Messages get here after the filters, so this is where photos are looked up.
	// A redacted message has nothing to look one up by, and a hash in place of
	// a tail code must not be asked about.
	if !d.Anonymised && slices.ContainsFunc(receivers, core.Receiver.Configured) {
		AddPhotoLinks(s, d.Message)
	}
	var errs []error
	row := -1
	for _, a := range receivers {
		if !a.Configured() {
			continue
		}
		// The step's send rows are one for each configured receiver, in this order.
		row++
		if d.Trace != nil {
			d.Ref = &core.SendRef{T: d.Trace, I: d.SendRow + row}
		}
		if d.SentTo != nil {
			d.Name = d.Names[row]
			if slices.Contains(d.Had, d.Name) {
				d.Note()
				d.Ref.Result(core.ResultSkipped, false)
				continue
			}
		}
		// Loading the config checks Delay.
		if wait, _ := a.DelayFor(); wait > 0 {
			// The switch is checked again when the send is due. On already, the
			// message must not come round again at the next start either.
			if a.IsPublic() && killSwitchOn() {
				d.Skip()
			}
			d.Ref.Wait()
			hold(s, a, d, wait)
		} else if err := SendTo(s, a, d); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", a.Name(), err))
		}
	}
	return errors.Join(errs...)
}

// Recipient names a receiver so that the next start knows it, wherever its step is by
// then: its kind and a hash of its settings. An edit makes another name, which has no
// message yet.
//
// The hash has no key, so with a copy of the database a guess at the settings can be
// checked. The settings named Password are left out of it, but nothing else is: a
// login in an address, in Apprise's URLs or in an Authorization header is in it, and
// so are the tokens, which say whose account it is.
func Recipient(a core.Receiver) string {
	// Of plain values only, which cannot fail.
	settings, _ := json.Marshal(a)
	var named map[string]any
	_ = json.Unmarshal(settings, &named)
	maps.DeleteFunc(named, func(name string, _ any) bool { return strings.HasSuffix(name, "Password") })
	// A setting that a later version adds is empty at first, and changes no name.
	settings, _ = json.Marshal(withoutEmpty(named))
	sum := sha256.Sum256(settings)
	return fmt.Sprintf("%s/%x", a.Info().Block, sum[:8])
}

// withoutEmpty is a value read from JSON without what is empty in it, at every
// depth, and nil if nothing is left. In a list an empty value keeps its place.
func withoutEmpty(value any) any {
	switch v := value.(type) {
	case map[string]any:
		maps.DeleteFunc(v, func(name string, of any) bool { v[name] = withoutEmpty(of); return v[name] == nil })
		if len(v) == 0 {
			return nil
		}
	case []any:
		if len(v) == 0 {
			return nil
		}
		for i := range v {
			v[i] = withoutEmpty(v[i])
		}
	case string, float64, bool:
		if reflect.ValueOf(v).IsZero() {
			return nil
		}
	}
	return value
}

// Sends the kill switch stopped.
var KilledSends atomic.Uint64

// killSwitchOn tells whether the file that stops public posts is there. A path
// that cannot be checked counts as there.
func killSwitchOn() bool {
	path := core.Settings.PublicKillSwitchFile
	if path == "" {
		return false
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(filepath.Dir(core.ConfigFilePath), path)
	}
	return core.Exists(path)
}

// outOfReach is where the store keeps the outage of one receiver of one step.
type outOfReach struct {
	step     int
	receiver string
}

// outage is that a receiver could not be reached. It ends when a send works or
// the service answers.
type outage struct {
	// Until when it is left alone, if its last try was a slow one.
	until time.Time
	why   string
}

const (
	// A try that fails after longer than this has held up the messages behind it.
	// It goes by the clock and not by the error, as a host that is switched off
	// answers with "no route" after three seconds, which is no time limit.
	slowTry = time.Second
	// How long a receiver is left alone after one.
	leftAlone = time.Minute
)

// errLeftOut is what a receiver's Send returns for a message that is not for
// it. That is no failure, and nothing was sent.
var errLeftOut = errors.New("left out")

// saidError is a failure the log has had already. The send counts and shows as
// failed; only the log line for every further message is saved.
type saidError struct{ error }

func (e saidError) Unwrap() error { return e.error }

// SendTo sends to one receiver, now. Every send goes through it.
func SendTo(s *core.Store, a core.Receiver, d core.Delivery) error {
	if a.IsPublic() {
		// The config check sees to this; sending would not be undone.
		if a.UnredactedPublic() && (!d.Redacted || !Redactable(a)) {
			log.Error(core.Attention("%s is Public and the message was not redacted, not sent", a.Name()))
			d.Ref.Result(core.ResultRefused, false)
			return nil
		}
		// With AllowUnredactedPublic the line as received is what was agreed to.
		if d.Redacted && a.UnredactedPublic() {
			d.Raw = nil
		}
		d.Message = forPublic(d.Message)
		if core.Settings.HideOwnerNamesFromPublic {
			maskOwners(d.Message, d.Owners)
		}
	}
	var repeatable bool
	switch a.(type) {
	// A rare double post to Discord is better than a lost message, and Matrix
	// posts a repeated send once.
	case *DiscordReceiver, *MatrixReceiver:
		repeatable = true
	}
	// The receivers are called one after another, often by a single worker. One
	// that is down is waited for once, not for every message: until it is back,
	// each message has one try, and after a slow one none for a while. A delayed
	// receiver has a queue of its own, with nothing behind it to hold up.
	delayed := d.Stop != nil
	out := core.Keep(s, outOfReach{d.Step, a.Name()}, func() *atomic.Pointer[outage] { return new(atomic.Pointer[outage]) })
	var postID string
	// Of the last try. It is not made when the receiver is left alone.
	var tried bool
	var took time.Duration
	result := core.ResultSent
	err := core.SendWithRetry(repeatable, out.Load() != nil && !delayed, d.Stop, func() (err error) {
		// Here, so that it also stops a retry and a send that was held back.
		if a.IsPublic() && killSwitchOn() {
			result = core.ResultKilled
			d.Skip()
			log.Warn(core.Attention("%s: the public kill switch is on, not sent (%d skipped so far)", a.Name(), KilledSends.Add(1)))
			return nil
		}
		began := time.Now()
		if o := out.Load(); o != nil && !delayed && began.Before(o.until) {
			tried = false
			// In words only: the error itself would be waited for and tried again.
			err := fmt.Errorf("not tried, left alone for a minute after a try that took long to fail: %s", o.why)
			d.Ref.AddTry(core.TryOf(began, 0, err))
			return &core.PendingError{Err: err}
		}
		d.Ref.TakeStatus()
		// A panic in the receiver leaves the try open: it is closed as failed, and
		// not retried, so that the trace can settle. The panic goes on, with its
		// stack, to whatever recovers it.
		returned := false
		defer func() {
			if !returned {
				d.Ref.AddTry(core.TryOf(began, d.Ref.TakeStatus(), errors.New("the receiver panicked")))
				d.Ref.Result(core.ResultFailed, false)
			}
		}()
		postID, err = a.Send(s, d)
		returned = true
		tried, took = true, time.Since(began)
		if errors.Is(err, errLeftOut) {
			result = core.ResultSkipped
			return nil
		}
		d.Ref.AddTry(core.TryOf(began, d.Ref.TakeStatus(), err))
		return err
	})
	var pending *core.PendingError
	var status *core.StatusError
	errors.As(err, &pending)
	answered := errors.As(err, &status)
	switch slow := took > slowTry && !answered; {
	case !tried, result != core.ResultSent:
		// Not tried, which says nothing about the receiver.
	case err == nil, answered && pending == nil:
		out.Store(nil)
	case slow:
		out.Store(&outage{until: time.Now().Add(leftAlone), why: err.Error()})
	case pending != nil:
		out.Store(&outage{why: err.Error()})
	}
	// Counted here, so that a send that was held back counts too.
	switch {
	case err != nil:
		core.SendFailures.Add(a.Name())
		result = core.ResultFailed
	case result == core.ResultSent:
		core.SentTo.Add(a.Name())
	}
	d.Ref.Result(result, pending != nil)
	// Not by the error: a failure that was said before returns none.
	if result == core.ResultSent || result == core.ResultSkipped {
		d.Note()
	}
	var said saidError
	if errors.As(err, &said) {
		log.Debug(core.Aside("%s: %s", a.Name(), err))
		return nil
	}
	if _, ok := a.(core.Deleter); ok && err == nil && postID != "" {
		log.Info(core.Content("posted, take it down with -takedown "), core.Note("%s/%s/%s", StepName(d.Step), a.Info().Block, postID))
	}
	return err
}

// forPublic is a copy of the message as a receiver that anyone can read may have
// it. It has no looked-up route: adsbdb does not allow its routes to be
// published, and Airframes' are kept back too, as is its CPDLC instruction. The
// rest of what Airframes said is left out unless every Airframes annotator allows
// posting it again.
func forPublic(m core.APMessage) core.APMessage {
	public := annotators.WithoutRoute(m)
	airframes := slices.ContainsFunc(annotators.AnnotateSteps(), func(step annotators.AnnotateStep) bool {
		a := step.Airframes
		return a.Enabled && !a.AllowPublicRepost
	})
	maps.DeleteFunc(public, func(field string, _ any) bool {
		return airframes && strings.HasPrefix(field, annotators.AirframesAnnotator{}.Name()+".")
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
	// Generic webhook receiver. docs/webhook-recipes.md shows how to use custom payloads.
	Webhook WebHookReceiver
}
