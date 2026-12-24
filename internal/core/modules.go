package core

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
	Info() ModuleInfo
}

// ModuleInfo describes a module's block in a step.
type ModuleInfo struct {
	// The block's name in its step, such as Discord.
	Block string
	// The settings without which the module is off.
	Required []string
	// Settings that must be http:// or https:// addresses, if set.
	Addresses []TextSetting
	// Settings that are templates of message fields.
	Templates []TemplateSetting
	// Settings that name message fields.
	Fields []FieldSetting
	// Whatever else cannot work.
	Problems []error
}

type TextSetting struct{ Name, Value string }

type TemplateSetting struct {
	TextSetting
	// The template writes JSON.
	JSON bool
}

type FieldSetting struct {
	Name   string
	Fields []string
	// The texts it compares ACARSProcessor.From with.
	FromTexts []string
}

// An Annotator provides annotations to received messages. Annotations here just
// means additional fields and values.
type Annotator interface {
	Module
	// Annotate keeps in the store what it needs for the next message.
	Annotate(*Store, APMessage) (APMessage, error)
	// Every field the annotator can add.
	GetDefaultFields() []string
	// Empty values of what the annotator reads.
	Samples() []any
}

// Filterers evaluate fields provided by previous steps they are compatible
// with (like "ACARSMessage.AircraftGeolocation"). If the message is not
// filtered, it proceeds to the next step.
type Filterer interface {
	Module
	// The main entrypoint into a Filterer, returns true if the message
	// should be filtered. It keeps in the store what it needs for the next.
	Filter(*Store, APMessage) (filter bool, reason string, err error)
}

// Receivers are destinations where annotated and filtered messages are sent.
// An example is a webhook.
type Receiver interface {
	Module
	// Send sends a message, keeping in the store what it needs for the next.
	// postID names what was posted, for a Deleter, and may be empty.
	Send(*Store, Delivery) (postID string, err error)
	// Provided by embedding PublicPosting.
	UnredactedPublic() bool
	IsPublic() bool
	// Provided by embedding PublicationDelay.
	DelayFor() (time.Duration, error)
}

// Delivery is one message on its way to the receivers of a step.
type Delivery struct {
	Message APMessage
	// Who sent the message, from before SelectedFields.
	From string `json:"-" yaml:"-" ap:"-"`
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
	Skipped *bool `json:"-" yaml:"-" ap:"-"`
	// The names of the receivers that had the message when it was read, and where to
	// note those that have it now, a space after each. SentTo is nil for a message
	// that has no row.
	Had    []string `json:"-" yaml:"-" ap:"-"`
	SentTo *string  `json:"-" yaml:"-" ap:"-"`
	// The names of the step's receivers, and of the one being called, which the step
	// sets. One without a name is neither noted nor left out.
	Names []string `json:"-" yaml:"-" ap:"-"`
	Name  string   `json:"-" yaml:"-" ap:"-"`
	// Closed to end the waits of a delayed send. nil for any other.
	Stop <-chan struct{} `json:"-" yaml:"-" ap:"-"`
	// Message was redacted and has had nothing added since.
	Redacted bool `json:"-" yaml:"-" ap:"-"`
	// The owner and operator names that lookups returned, which a public
	// receiver may have to hide.
	Owners []string `json:"-" yaml:"-" ap:"-"`
	// A step redacted it, so there is nothing to look the aircraft up by.
	Anonymised bool `json:"-" yaml:"-" ap:"-"`
	// The trace of the message and the index of the first send row of this step,
	// nil for a message that has none.
	Trace   *Trace `json:"-" yaml:"-" ap:"-"`
	SendRow int    `json:"-" yaml:"-" ap:"-"`
	// The send row of the receiver being called. Set by the step.
	Ref *SendRef `json:"-" yaml:"-" ap:"-"`
}

// A Deleter is a receiver that can take down what it posted.
type Deleter interface {
	Delete(s *Store, postID string) error
}

// PublicPosting marks a receiver that anyone can read.
type PublicPosting struct {
	// Set when anyone can read what this receiver is sent, such as a public channel or account. The program then does not start unless AllowUnredactedPublic is set too.
	Public bool `json:",omitempty" jsonschema:"default=false" default:"false"`
	// Accept that a Public receiver is sent messages as they were received, which can name people and carry what was never meant to be published.
	AllowUnredactedPublic bool `json:",omitempty" jsonschema:"default=false" default:"false"`
}

func (p PublicPosting) IsPublic() bool { return p.Public }

// PointlessAllow tells whether unredacted posting is accepted for a receiver
// that is not marked Public.
func (p PublicPosting) PointlessAllow() bool { return p.AllowUnredactedPublic && !p.Public }

// UnredactedPublic tells whether the receiver is public without the user having
// accepted that messages are sent as received.
func (p PublicPosting) UnredactedPublic() bool {
	return p.Public && !p.AllowUnredactedPublic
}

type PrecompiledRegex map[string]*regexp.Regexp

// SecretSetting is a module setting that may name a file. A module with any
// lists them in a secrets method.
type SecretSetting struct {
	Name  string
	Value *string
}

// Note notes that the receiver being called has the message.
func (d Delivery) Note() {
	if d.SentTo != nil && d.Name != "" {
		*d.SentTo += d.Name + " "
	}
}

// Skip notes that the kill switch kept the message from a receiver.
func (d Delivery) Skip() {
	if d.Skipped != nil {
		*d.Skipped = true
	}
}
