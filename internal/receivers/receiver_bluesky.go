package receivers

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	log "github.com/sirupsen/logrus"
)

type BlueskyReceiver struct {
	core.PublicPosting
	core.PublicationDelay
	// The server that holds the account.
	Service string `json:",omitempty" jsonschema:"default=https://bsky.social" default:"https://bsky.social" sendsto:"true"`
	// The account's handle.
	Identifier string `jsonschema:"required" default:"yourname.bsky.social"`
	// An app password, made in the account's settings. Not the account's password.
	AppPassword string `jsonschema:"required" default:"abcd-efgh-ijkl-mnop" secret:"true"`
	// Go template for the post, which is cut at 300 characters. Links in it are not made clickable. Unset sends the tail code and the text.
	PostGoTemplate string `json:",omitempty" default:"New message from aircraft! Message is: {{ index . \"ACARSProcessor.MessageText\" }}"`
}

const (
	blueskyService = "https://bsky.social"
	// Bluesky takes 300 graphemes. Counting characters cuts no later.
	blueskyCharacters = 300
	blueskyPost       = "app.bsky.feed.post"
	blueskyGetRecord  = "com.atproto.repo.getRecord"
	// How long a refused login is not tried again.
	blueskyLoginCooldown = 15 * time.Minute
)

// What a record key may hold.
var blueskyRecordKey = regexp.MustCompile(`^[A-Za-z0-9._~:-]{1,512}$`)

func (b BlueskyReceiver) Name() string {
	return reflect.TypeOf(b).Name()
}

func (b BlueskyReceiver) Info() core.ModuleInfo {
	return core.ModuleInfo{
		Block:     "Bluesky",
		Required:  []string{"Identifier", "AppPassword"},
		Addresses: []core.TextSetting{{Name: "Service", Value: b.Service}},
		Templates: []core.TemplateSetting{{TextSetting: core.TextSetting{Name: "PostGoTemplate", Value: b.PostGoTemplate}}},
	}
}

func (b *BlueskyReceiver) Secrets() []core.SecretSetting {
	return []core.SecretSetting{{Name: "AppPassword", Value: &b.AppPassword}}
}

func (b *BlueskyReceiver) SetDefaults() {
	if b.Configured() {
		core.SetIfUnset(&b.Service, blueskyService)
		core.SetIfUnset(&b.PostGoTemplate, core.DefaultTextTemplate)
	}
}

func (b BlueskyReceiver) Configured() bool {
	return b.Identifier != "" && b.AppPassword != ""
}

// BlueskyKey is one account's session.
type BlueskyKey struct{ Service, Identifier, Password string }

// BlueskySession is a login, kept because servers allow few of them.
type BlueskySession struct {
	lock    sync.Mutex
	Access  string `json:"accessJwt"`
	Refresh string `json:"refreshJwt"`
	DID     string `json:"did"`
	// A login the server refused, not tried again before then.
	refused      error
	RefusedUntil time.Time `json:"-" yaml:"-" ap:"-"`
}

// xrpc calls a method of the server. body and result may be nil. A refusal
// carries the server's name for it.
func (b BlueskyReceiver) xrpc(ref *core.SendRef, method, token string, body, result any) (code string, err error) {
	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return "", err
		}
		reader = bytes.NewReader(encoded)
	}
	verb, address := http.MethodPost, strings.TrimSuffix(cmp.Or(b.Service, blueskyService), "/")+"/xrpc/"+method
	// getRecord only reads, so its parameters go in the address.
	if parameters, ok := body.(map[string]any); ok && method == blueskyGetRecord {
		query := url.Values{}
		for name, value := range parameters {
			query.Set(name, fmt.Sprint(value))
		}
		verb, address, body, reader = http.MethodGet, address+"?"+query.Encode(), nil, nil
	}
	req, err := core.NewRequestFor(ref, verb, address, reader)
	if err != nil {
		return "", err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	reply, _, err := core.DoRequest(req, core.ReplyLimit)
	if err != nil {
		var refusal struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(reply, &refusal) == nil && refusal.Error != "" {
			return refusal.Error, fmt.Errorf("%w: %s", err, refusal.Error)
		}
		return "", err
	}
	if result == nil {
		return "", nil
	}
	return "", json.Unmarshal(reply, result)
}

// login makes a new session. The lock is held.
func (b BlueskyReceiver) login(ref *core.SendRef, session *BlueskySession) error {
	if time.Now().Before(session.RefusedUntil) {
		return session.refused
	}
	_, err := b.xrpc(ref, "com.atproto.server.createSession", "",
		map[string]string{"identifier": b.Identifier, "password": b.AppPassword}, session)
	if err != nil {
		err = fmt.Errorf("logging in: %w", err)
		// Nothing was posted, so whatever may pass is worth another try.
		if after, retry := core.ShouldRetry(err, true); retry {
			return &core.RetriableError{Err: err, RetryAfter: after}
		}
		var status *core.StatusError
		if errors.As(err, &status) && status.Code == http.StatusUnauthorized {
			session.refused, session.RefusedUntil = err, time.Now().Add(blueskyLoginCooldown)
		}
		return err
	}
	return nil
}

// expired tells whether the server refused the token.
func expired(code string, err error) bool {
	var status *core.StatusError
	return code == "ExpiredToken" || code == "InvalidToken" ||
		errors.As(err, &status) && status.Code == http.StatusUnauthorized
}

// do calls a method on the account's repository, logging in or renewing the
// session as needed.
func (b BlueskyReceiver) do(ref *core.SendRef, s *core.Store, method string, body map[string]any, result any) error {
	key := BlueskyKey{b.Service, b.Identifier, b.AppPassword}
	session := core.Keep(s, key, func() *BlueskySession { return &BlueskySession{} })
	session.lock.Lock()
	defer session.lock.Unlock()
	if session.Access == "" {
		if err := b.login(ref, session); err != nil {
			return err
		}
	}
	body["repo"] = session.DID
	code, err := b.xrpc(ref, method, session.Access, body, result)
	if !expired(code, err) {
		return err
	}
	if _, err := b.xrpc(ref, "com.atproto.server.refreshSession", session.Refresh, nil, session); err != nil {
		if err := b.login(ref, session); err != nil {
			session.Access = ""
			return err
		}
	}
	body["repo"] = session.DID
	_, err = b.xrpc(ref, method, session.Access, body, result)
	return err
}

func (b BlueskyReceiver) Send(s *core.Store, d core.Delivery) (string, error) {
	// A mention is not made without a facet, but other clients may link one.
	text, err := core.RenderTemplate(b.Name(), cmp.Or(b.PostGoTemplate, core.DefaultTextTemplate), withoutMentions(d.Message))
	if err != nil {
		return "", err
	}
	log.Debug(core.Content("%s: calling receiver", b.Name()))
	var posted struct {
		URI string `json:"uri"`
	}
	err = b.do(d.Ref, s, "com.atproto.repo.createRecord", map[string]any{
		"collection": blueskyPost,
		"record": map[string]any{
			"$type":     blueskyPost,
			"text":      core.Trunc(blueskyCharacters, text),
			"createdAt": time.Now().UTC().Format(time.RFC3339),
		},
	}, &posted)
	if err != nil {
		return "", err
	}
	// The record key, the last part of at://<account>/<collection>/<key>.
	return posted.URI[strings.LastIndex(posted.URI, "/")+1:], nil
}

// Delete takes down a post.
func (b BlueskyReceiver) Delete(s *core.Store, postID string) error {
	if !blueskyRecordKey.MatchString(postID) {
		return fmt.Errorf("%q is not a Bluesky record key", postID)
	}
	// deleteRecord succeeds also when there is nothing to delete.
	if err := b.do(nil, s, blueskyGetRecord, map[string]any{"collection": blueskyPost, "rkey": postID}, nil); err != nil {
		if strings.Contains(err.Error(), "RecordNotFound") {
			return fmt.Errorf("post %s was not found: %w", postID, err)
		}
		return fmt.Errorf("looking for the post: %w", err)
	}
	return b.do(nil, s, "com.atproto.repo.deleteRecord", map[string]any{"collection": blueskyPost, "rkey": postID}, nil)
}
