package receivers

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/http"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	log "github.com/sirupsen/logrus"
)

type TelegramReceiver struct {
	core.PublicPosting
	core.PublicationDelay
	// The token @BotFather gave your bot.
	BotToken string `jsonschema:"required" default:"123456:made-up-token" secret:"true"`
	// The chat to post in: its number, or @channelname. The bot must be a member.
	ChatID string `jsonschema:"required" default:"@yourchannel"`
	// The topic to post in, in a group with topics.
	MessageThreadID int `json:",omitempty" jsonschema:"default=0,minimum=0" default:"0"`
	// HTML lets the template use Telegram's tags; the text of messages is escaped. none sends plain text.
	ParseMode string `json:",omitempty" jsonschema:"default=HTML,enum=HTML,enum=none" default:"HTML"`
	// Post without a sound.
	DisableNotification bool `json:",omitempty" jsonschema:"default=false" default:"false"`
	// Go template for the message. Insert fields like this: `{{ index . "ACARSProcessor.TailCode" }}`. Unset sends the tail code and the text.
	MessageGoTemplate string `json:",omitempty" default:"<b>{{ index . \"ACARSProcessor.TailCode\" }}</b> {{ index . \"ACARSProcessor.MessageText\" }}"`
}

// TelegramAPI is where the Bot API is. Tests replace it.
var TelegramAPI = "https://api.telegram.org"

// Longest message Telegram takes, counted without the markup.
const TelegramCharacters = 4096

var (
	// A token is part of the address, so nothing in it may change the path.
	telegramToken = regexp.MustCompile(`^[0-9]+:[A-Za-z0-9_-]+$`)
	telegramModes = []string{"HTML", "none"}
	htmlTag       = regexp.MustCompile(`<[^>]*>`)
)

func (t TelegramReceiver) Name() string {
	return reflect.TypeOf(t).Name()
}

func (t TelegramReceiver) Info() core.ModuleInfo {
	info := core.ModuleInfo{
		Block:     "Telegram",
		Required:  []string{"BotToken", "ChatID"},
		Templates: []core.TemplateSetting{{TextSetting: core.TextSetting{Name: "MessageGoTemplate", Value: t.MessageGoTemplate}}},
	}
	problem := func(format string, args ...any) {
		info.Problems = append(info.Problems, fmt.Errorf(info.Block+": "+format, args...))
	}
	// The value is not repeated.
	if t.BotToken != "" && !telegramToken.MatchString(t.BotToken) {
		problem("BotToken does not look like a token from @BotFather")
	}
	if v := t.ParseMode; v != "" && !slices.Contains(telegramModes, v) {
		problem("ParseMode %q is not HTML or none", v)
	}
	return info
}

func (t *TelegramReceiver) Secrets() []core.SecretSetting {
	return []core.SecretSetting{{Name: "BotToken", Value: &t.BotToken}}
}

func (t *TelegramReceiver) SetDefaults() {
	if t.Configured() {
		core.SetIfUnset(&t.MessageGoTemplate, core.DefaultTextTemplate)
		core.SetIfUnset(&t.ParseMode, "HTML")
	}
}

func (t TelegramReceiver) Configured() bool {
	return t.BotToken != "" && t.ChatID != ""
}

// Call calls a method of the Bot API and reads its result.
func (t TelegramReceiver) Call(ref *core.SendRef, method string, parameters, result any) error {
	body, err := json.Marshal(parameters)
	if err != nil {
		return err
	}
	req, err := core.NewRequestFor(ref, "POST", TelegramAPI+"/bot"+t.BotToken+"/"+method, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	reply, _, err := core.DoRequest(req, core.ReplyLimit)
	var response struct {
		Result      json.RawMessage `json:"result"`
		Description string          `json:"description"`
		Parameters  struct {
			RetryAfter int `json:"retry_after"`
		} `json:"parameters"`
	}
	decodeErr := json.Unmarshal(reply, &response)
	var status *core.StatusError
	switch {
	case errors.As(err, &status) && status.Code == http.StatusTooManyRequests:
		return &core.RetriableError{Err: err, RetryAfter: max(status.RetryAfter, time.Duration(response.Parameters.RetryAfter)*time.Second)}
	case errors.As(err, &status) && response.Description != "":
		// Telegram says what is wrong, such as a chat it cannot find.
		return fmt.Errorf("%w: %s", err, response.Description)
	case err != nil:
		return err
	case decodeErr != nil:
		return fmt.Errorf("unreadable reply: %w", decodeErr)
	}
	return json.Unmarshal(response.Result, result)
}

type telegramMessage struct {
	ChatID              string `json:"chat_id"`
	MessageThreadID     int    `json:"message_thread_id,omitempty"`
	Text                string `json:"text"`
	ParseMode           string `json:"parse_mode,omitempty"`
	DisableNotification bool   `json:"disable_notification,omitempty"`
	LinkPreviewOptions  struct {
		IsDisabled bool `json:"is_disabled"`
	} `json:"link_preview_options"`
}

// Text renders the message and says which parse mode it is in.
func (t TelegramReceiver) Text(m core.APMessage) (text, parseMode string, err error) {
	// The text comes from the radio: it mentions nobody and writes no markup.
	m = withoutMentions(m)
	asHTML := t.ParseMode != "none"
	if asHTML {
		m = core.MapText(m, html.EscapeString)
	}
	text, err = core.RenderTemplate(t.Name(), t.MessageGoTemplate, m)
	if err != nil {
		return "", "", err
	}
	plain := text
	if asHTML {
		// What a template writes for a field the message lacks, which Telegram
		// refuses as a tag. Text from the radio cannot hold it: it is escaped.
		text = strings.ReplaceAll(text, "<no value>", "")
		parseMode, plain = "HTML", html.UnescapeString(htmlTag.ReplaceAllString(text, ""))
	}
	// Cutting markup could leave a tag open, which Telegram refuses, so a
	// message that is too long goes without it.
	if Utf16Len(plain) > TelegramCharacters {
		return truncate(plain, "", TelegramCharacters), "", nil
	}
	return text, parseMode, nil
}

func (t TelegramReceiver) Send(_ *core.Store, d core.Delivery) (string, error) {
	message := telegramMessage{
		ChatID:              t.ChatID,
		MessageThreadID:     t.MessageThreadID,
		DisableNotification: t.DisableNotification,
	}
	message.LinkPreviewOptions.IsDisabled = true
	var err error
	if message.Text, message.ParseMode, err = t.Text(d.Message); err != nil {
		return "", err
	}
	log.Debug(core.Content("%s: calling receiver", t.Name()))
	var posted struct {
		ID int64 `json:"message_id"`
	}
	if err := t.Call(d.Ref, "sendMessage", message, &posted); err != nil {
		return "", err
	}
	return strconv.FormatInt(posted.ID, 10), nil
}

// Delete takes down a message. Telegram allows that for 48 hours.
func (t TelegramReceiver) Delete(_ *core.Store, postID string) error {
	id, err := strconv.ParseInt(strings.TrimSpace(postID), 10, 64)
	if err != nil || id <= 0 {
		return fmt.Errorf("%q is not a Telegram message ID", postID)
	}
	var deleted bool
	return t.Call(nil, "deleteMessage", map[string]any{"chat_id": t.ChatID, "message_id": id}, &deleted)
}
