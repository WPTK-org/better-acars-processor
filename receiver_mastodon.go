package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"reflect"
	"sort"
	"strings"
	"text/template"

	"github.com/mattn/go-mastodon"
	log "github.com/sirupsen/logrus"
)

type MastodonReceiver struct {
	Module   `json:"-"`
	Receiver `json:"-"`
	// Full URL to the Mastodon server
	Server string `jsonschema:"required,example=https://mastodon.social,default=https://mastodon.social" default:"https://mastodon.social"`
	// Get this from your Mastodon server
	ClientID string `jsonschema:"required,default=Get this from your Mastodon server" default:"1f2a3c4e-9b83736f"`
	// Get this from your Mastodon server
	ClientSecret string `jsonschema:"required,default=Get this from your Mastodon server" default:"1f2a3c4e-9b83736f"`
	// Get this from your Mastodon server
	AccessToken string `jsonschema:"required,default=Get this from your Mastodon server" default:"1f2a3c4e-9b83736f"`
	// Visibility for posts. MUST BE ONE OF: public,unlisted,private,direct
	Visibility string `jsonschema:"required,example=public,example=unlisted,example=private,example=direct,default=unlisted" default:"unlisted"`
	// Go template for the post. Insert fields like this: `{{ index . "ACARSProcessor.TailCode" }}`
	PostGoTemplate string `jsonschema:"example=New message from aircraft! Message is {{ index . \"ACARSProcessor.MessageText\" }}" default:"New message from aircraft! Message is: {{ index . \"ACARSMessage.MessageText\" }}"`
}

func (mr MastodonReceiver) Name() string {
	return reflect.TypeOf(mr).Name()
}

func (f MastodonReceiver) Configured() bool {
	return !reflect.DeepEqual(f, MastodonReceiver{})
}

func (f MastodonReceiver) GetDefaultFields() (s []string) {
	for f := range FormatAsAPMessage(MastodonReceiver{}, "") {
		s = append(s, f)
	}
	sort.Strings(s)
	return s
}

// withoutMentions copies m with a zero-width space after every @ in its text,
// so that what came over the radio cannot mention an account.
func withoutMentions(m APMessage) APMessage {
	safe := APMessage{}
	for key, value := range m {
		if text, ok := value.(string); ok {
			value = strings.ReplaceAll(text, "@", "@\u200b")
		}
		safe[key] = value
	}
	return safe
}

func (mr MastodonReceiver) Send(m APMessage) error {
	mstdn := mastodon.NewClient(&mastodon.Config{
		Server:       mr.Server,
		ClientID:     mr.ClientID,
		ClientSecret: mr.ClientSecret,
		AccessToken:  mr.AccessToken,
	})
	mstdn.Client = *httpClient
	mstdn.UserAgent = WebhookUserAgent
	if mr.Server == "" {
		return fmt.Errorf("Mastodon server URL not specified")
	}
	var status string
	t := template.New(mr.Name())
	tp, err := t.Parse(mr.PostGoTemplate)
	if err != nil {
		return err
	}
	b := bytes.Buffer{}
	err = tp.Execute(&b, withoutMentions(m))
	if err != nil {
		return err
	}
	br, err := io.ReadAll(&b)
	if err != nil {
		return err
	}
	status = string(br)
	toot := mastodon.Toot{
		Status:     status,
		Visibility: mr.Visibility,
	}
	log.Debug(Aside("%s: calling receiver", mr.Name()))
	// The library retries a 429 until this deadline.
	ctx, cancel := context.WithTimeout(shutdownContext, 2*httpTimeout)
	defer cancel()
	post, err := mstdn.PostStatus(ctx, &toot)
	if err != nil {
		return fmt.Errorf("posting failed, err: %w", redactError(err))
	}
	log.Debug(Aside("%s: status posted, ID %s", mr.Name(), post.ID))
	return nil
}
