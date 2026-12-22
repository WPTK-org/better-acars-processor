package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/mattn/go-mastodon"
	log "github.com/sirupsen/logrus"
)

type MastodonReceiver struct {
	PublicPosting
	PublicationDelay
	// Full URL to the Mastodon server
	Server string `jsonschema:"required,example=https://mastodon.social,default=https://mastodon.social" default:"https://mastodon.social"`
	// Get this from your Mastodon server
	ClientID string `jsonschema:"required,default=Get this from your Mastodon server" default:"1f2a3c4e-9b83736f"`
	// Get this from your Mastodon server
	ClientSecret string `jsonschema:"required,default=Get this from your Mastodon server" default:"1f2a3c4e-9b83736f"`
	// Get this from your Mastodon server
	AccessToken string `jsonschema:"required,default=Get this from your Mastodon server" default:"1f2a3c4e-9b83736f"`
	// Visibility for posts. MUST BE ONE OF: public,unlisted,private,direct
	Visibility string `jsonschema:"required,enum=public,enum=unlisted,enum=private,enum=direct,default=unlisted" default:"unlisted"`
	// Longest post the server takes, in characters; a longer one is cut. A link counts as 23. Unset means 500.
	MaxCharacters int `json:",omitempty" jsonschema:"default=500,minimum=0" default:"500"`
	// Go template for the post. Insert fields like this: `{{ index . "ACARSProcessor.TailCode" }}`
	PostGoTemplate string `jsonschema:"example=New message from aircraft! Message is {{ index . \"ACARSProcessor.MessageText\" }}" default:"New message from aircraft! Message is: {{ index . \"ACARSProcessor.MessageText\" }}"`
}

func (mr MastodonReceiver) Name() string {
	return reflect.TypeOf(mr).Name()
}

func (mr MastodonReceiver) info() moduleInfo {
	info := moduleInfo{
		block:     "Mastodon",
		required:  []string{"Server", "AccessToken"},
		addresses: []textSetting{{"Server", mr.Server}},
		templates: []templateSetting{{textSetting: textSetting{"PostGoTemplate", mr.PostGoTemplate}}},
	}
	if n := mr.MaxCharacters; n < 0 {
		info.problems = append(info.problems, fmt.Errorf("%s: MaxCharacters: %d is negative", info.block, n))
	}
	if v := mr.Visibility; v != "" && !slices.Contains(mastodonVisibilities, v) {
		info.problems = append(info.problems, fmt.Errorf("%s: Visibility %q is not one of %s", info.block, v, strings.Join(mastodonVisibilities, ", ")))
	}
	return info
}

func (mr *MastodonReceiver) secrets() []secretSetting {
	return []secretSetting{{"ClientID", &mr.ClientID}, {"ClientSecret", &mr.ClientSecret}, {"AccessToken", &mr.AccessToken}}
}

// Without a Visibility the account's own default applies, which may be public.
func (mr *MastodonReceiver) setDefaults() {
	if mr.Server != "" {
		setIfUnset(&mr.Visibility, "unlisted")
	}
}

var mastodonVisibilities = []string{"public", "unlisted", "private", "direct"}

func (f MastodonReceiver) Configured() bool {
	return f.Server != "" && f.AccessToken != ""
}

// Mastodon's own limit, and what it counts any link as.
const (
	mastodonCharacters = 500
	mastodonLinkLength = 23
)

var linkStart = regexp.MustCompile(`^https?://\S+`)

// fitStatus cuts a post to limit characters as Mastodon counts them, between
// characters and without leaving part of a link.
func fitStatus(status string, limit int) string {
	// Where the cut would be, with room for the ellipsis.
	length, cut := 0, 0
	for i := 0; i < len(status); {
		_, size := utf8.DecodeRuneInString(status[i:])
		counts := 1
		if link := linkStart.FindString(status[i:]); link != "" {
			size, counts = len(link), mastodonLinkLength
		}
		length += counts
		i += size
		if length <= limit-1 {
			cut = i
		}
	}
	if length <= limit {
		return status
	}
	return status[:cut] + "…"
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

// client is a client of the server that lets our own retries handle limits.
func (mr MastodonReceiver) client() (*mastodon.Client, error) {
	if mr.Server == "" {
		return nil, errors.New("no Mastodon server URL specified")
	}
	mstdn := mastodon.NewClient(&mastodon.Config{
		Server:       mr.Server,
		ClientID:     mr.ClientID,
		ClientSecret: mr.ClientSecret,
		AccessToken:  mr.AccessToken,
	})
	mstdn.Client = *httpClient
	mstdn.Transport = refuseRateLimits{}
	mstdn.UserAgent = WebhookUserAgent
	return mstdn, nil
}

func (mr MastodonReceiver) Send(_ *store, d Delivery) (string, error) {
	mstdn, err := mr.client()
	if err != nil {
		return "", err
	}
	status, err := renderTemplate(mr.Name(), mr.PostGoTemplate, withoutMentions(d.Message))
	if err != nil {
		return "", err
	}
	toot := mastodon.Toot{
		Status:     fitStatus(status, cmp.Or(mr.MaxCharacters, mastodonCharacters)),
		Visibility: mr.Visibility,
	}
	log.Debug(Aside("%s: calling receiver", mr.Name()))
	ctx, cancel := context.WithTimeout(shutdownContext, 2*httpTimeout)
	defer cancel()
	post, err := mstdn.PostStatus(ctx, &toot)
	if err != nil {
		return "", fmt.Errorf("posting failed, err: %w", redactError(err))
	}
	return string(post.ID), nil
}

// Delete takes down a status.
func (mr MastodonReceiver) Delete(_ *store, postID string) error {
	// Mastodon's IDs are numbers; anything else could change the path.
	if _, err := strconv.ParseUint(postID, 10, 64); err != nil {
		return fmt.Errorf("%q is not a Mastodon status ID", postID)
	}
	mstdn, err := mr.client()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(shutdownContext, 2*httpTimeout)
	defer cancel()
	if err := mstdn.DeleteStatus(ctx, mastodon.ID(postID)); err != nil {
		return fmt.Errorf("deleting failed, err: %w", redactError(err))
	}
	return nil
}
