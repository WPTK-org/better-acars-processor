package receivers

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	log "github.com/sirupsen/logrus"
)

type MatrixReceiver struct {
	core.PublicPosting
	core.PublicationDelay
	// Address of your homeserver.
	Homeserver string `jsonschema:"required,example=https://matrix.org" default:"https://matrix.org" sendsto:"true"`
	// An access token of the account that posts.
	AccessToken string `jsonschema:"required" default:"syt_made-up" secret:"true"`
	// The room to post in, by its ID (it starts with !), not by an alias. The account must have joined it. Encrypted rooms get the message unencrypted.
	RoomID string `jsonschema:"required" default:"!abcdefgh:matrix.org"`
	// Go template for the message. Insert fields like this: `{{ index . "ACARSProcessor.TailCode" }}`. Unset sends the tail code and the text.
	MessageGoTemplate string `json:",omitempty" default:"New message from aircraft! Message is: {{ index . \"ACARSProcessor.MessageText\" }}"`
}

// shortcut: a Matrix event may be 65536 bytes, and the text is in it twice,
// escaped once; raise this if longer messages matter.
const matrixCharacters = 8000

func (m MatrixReceiver) Name() string {
	return reflect.TypeOf(m).Name()
}

func (m MatrixReceiver) Info() core.ModuleInfo {
	info := core.ModuleInfo{
		Block:     "Matrix",
		Required:  []string{"Homeserver", "AccessToken", "RoomID"},
		Addresses: []core.TextSetting{{Name: "Homeserver", Value: m.Homeserver}},
		Templates: []core.TemplateSetting{{TextSetting: core.TextSetting{Name: "MessageGoTemplate", Value: m.MessageGoTemplate}}},
	}
	if m.RoomID != "" && !strings.HasPrefix(m.RoomID, "!") {
		info.Problems = []error{fmt.Errorf("%s: RoomID %q is not a room ID (a room ID starts with an exclamation mark)", info.Block, m.RoomID)}
	}
	return info
}

func (m *MatrixReceiver) Secrets() []core.SecretSetting {
	return []core.SecretSetting{{Name: "AccessToken", Value: &m.AccessToken}}
}

func (m *MatrixReceiver) SetDefaults() {
	if m.Configured() {
		core.SetIfUnset(&m.MessageGoTemplate, core.DefaultTextTemplate)
	}
}

func (m MatrixReceiver) Configured() bool {
	return m.Homeserver != "" && m.AccessToken != "" && m.RoomID != ""
}

// Put sends content to a path under the room and reads the event ID.
func (m MatrixReceiver) Put(ref *core.SendRef, content any, path ...string) (string, error) {
	body, err := json.Marshal(content)
	if err != nil {
		return "", err
	}
	address, err := url.Parse(m.Homeserver)
	if err != nil {
		return "", errors.New("invalid URL")
	}
	elements := []string{"_matrix/client/v3/rooms", url.PathEscape(m.RoomID)}
	for _, p := range path {
		elements = append(elements, url.PathEscape(p))
	}
	req, err := core.NewRequestFor(ref, http.MethodPut, address.JoinPath(elements...).String(), bytes.NewReader(body)) // #nosec G125 -- escaped, and an ID starts with ! or $ or is hex
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+m.AccessToken)
	reply, _, err := core.DoRequest(req, core.ReplyLimit)
	var response struct {
		EventID    string `json:"event_id"`
		Code       string `json:"errcode"`
		RetryAfter int    `json:"retry_after_ms"`
	}
	decodeErr := json.Unmarshal(reply, &response)
	var status *core.StatusError
	switch {
	case errors.As(err, &status) && status.Code == http.StatusTooManyRequests:
		return "", &core.RetriableError{Err: err, RetryAfter: max(status.RetryAfter, time.Duration(response.RetryAfter)*time.Millisecond)}
	case errors.As(err, &status) && response.Code != "":
		return "", fmt.Errorf("%w: %s", err, response.Code)
	case err != nil:
		return "", err
	case decodeErr != nil:
		return "", fmt.Errorf("unreadable reply: %w", decodeErr)
	}
	return response.EventID, nil
}

// transaction names a send, so that the homeserver posts it once however often
// it is tried.
func transaction(v any) (string, error) {
	b, err := json.Marshal(v)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), err
}

func (m MatrixReceiver) Send(_ *core.Store, d core.Delivery) (string, error) {
	text, err := core.RenderTemplate(m.Name(), cmp.Or(m.MessageGoTemplate, core.DefaultTextTemplate), d.Message)
	if err != nil {
		return "", err
	}
	text = truncate(text, "", matrixCharacters)
	// The step, so that two Matrix blocks both post; the message's own ID, so
	// that the same text received again is posted too.
	txn, err := transaction([]any{d.Step, d.ID, text})
	if err != nil {
		return "", err
	}
	log.Debug(core.Content("%s: calling receiver", m.Name()))
	return m.Put(d.Ref, map[string]any{
		"msgtype":        "m.text",
		"body":           text,
		"format":         "org.matrix.custom.html",
		"formatted_body": "<pre><code>" + html.EscapeString(text) + "</code></pre>",
		// The text comes from the radio: mention nobody.
		"m.mentions": struct{}{},
	}, "send", "m.room.message", txn)
}

// Delete redacts a message.
func (m MatrixReceiver) Delete(_ *core.Store, postID string) error {
	if !strings.HasPrefix(postID, "$") {
		return fmt.Errorf("%q is not a Matrix event ID (they start with a dollar sign, so quote it for the shell)", postID)
	}
	txn, err := transaction(postID)
	if err != nil {
		return err
	}
	_, err = m.Put(nil, struct{}{}, "redact", postID, txn)
	return err
}
