package main

import (
	"regexp"
	"time"
)

// A module is one part of a step: a filter, an annotator or a receiver. Each
// kind has one list of its modules, the modules method of its step type.
type Module interface {
	// How the module should be named in logs and elsewhere
	Name() string
	// Returns whether or not the module is configured for a given step.
	Configured() bool
	// What loading the config checks about the module.
	info() moduleInfo
}

// moduleInfo describes a module's block in a step.
type moduleInfo struct {
	// The block's name in its step, such as Discord.
	block string
	// The settings without which the module is off.
	required []string
	// Settings that must be http:// or https:// addresses, if set.
	addresses []textSetting
	// Settings that are templates of message fields.
	templates []templateSetting
	// Settings that name message fields.
	fields []fieldSetting
	// Whatever else cannot work.
	problems []error
}

type textSetting struct{ name, value string }

type templateSetting struct {
	textSetting
	// The template writes JSON.
	json bool
}

type fieldSetting struct {
	name   string
	fields []string
}

// An Annotator provides annotations to received messages. Annotations here just
// means additional fields and values.
type Annotator interface {
	Module
	// Annotate keeps in the store what it needs for the next message.
	Annotate(*store, APMessage) (APMessage, error)
	// Every field the annotator can add.
	GetDefaultFields() []string
	// Empty values of what the annotator reads.
	samples() []any
}

// Filterers evaluate fields provided by previous steps they are compatible
// with (like "ACARSMessage.AircraftGeolocation"). If the message is not
// filtered, it proceeds to the next step.
type Filterer interface {
	Module
	// The main entrypoint into a Filterer, returns true if the message
	// should be filtered. It keeps in the store what it needs for the next.
	Filter(*store, APMessage) (filter bool, reason string, err error)
}

// Receivers are destinations where annotated and filtered messages are sent.
// An example is a webhook.
type Receiver interface {
	Module
	// Send sends a message, keeping in the store what it needs for the next.
	// postID names what was posted, for a Deleter, and may be empty.
	Send(*store, Delivery) (postID string, err error)
	// Provided by embedding PublicPosting.
	unredactedPublic() bool
	isPublic() bool
	// Provided by embedding PublicationDelay.
	delay() (time.Duration, error)
}

// Delivery is one message on its way to the receivers of a step.
type Delivery struct {
	Message APMessage
	// The line the message came from, as received. A message read back from
	// the database has it only if it was saved with a Forward receiver
	// configured.
	Raw []byte
	// The number of the step that sends it, from 1, or digestStep.
	Step int
	// Tells this message from every other one, the same after it is read back
	// from the database. "" for a message that does not come from a source.
	ID string
	// Set when the kill switch keeps the message from a public receiver. nil
	// when nothing asks.
	skipped *bool
	// Closed to end the waits of a delayed send. nil for any other.
	stop <-chan struct{}
	// Message was redacted and has had nothing added since.
	redacted bool
	// A step redacted it, so there is nothing to look the aircraft up by.
	anonymised bool
}

// A Deleter is a receiver that can take down what it posted.
type Deleter interface {
	Delete(s *store, postID string) error
}

// PublicPosting marks a receiver that anyone can read.
type PublicPosting struct {
	// Set when anyone can read what this receiver is sent, such as a public channel or account. The program then does not start unless AllowUnredactedPublic is set too.
	Public bool `json:",omitempty" jsonschema:"default=false" default:"false"`
	// Accept that a Public receiver is sent messages as they were received, which can name people and carry what was never meant to be published.
	AllowUnredactedPublic bool `json:",omitempty" jsonschema:"default=false" default:"false"`
}

func (p PublicPosting) isPublic() bool { return p.Public }

// pointlessAllow tells whether unredacted posting is accepted for a receiver
// that is not marked Public.
func (p PublicPosting) pointlessAllow() bool { return p.AllowUnredactedPublic && !p.Public }

// unredactedPublic tells whether the receiver is public without the user having
// accepted that messages are sent as received.
func (p PublicPosting) unredactedPublic() bool {
	return p.Public && !p.AllowUnredactedPublic
}

type PrecompiledRegex map[string]*regexp.Regexp

// secretSetting is a module setting that may name a file. A module with any
// lists them in a secrets method.
type secretSetting struct {
	name  string
	value *string
}
