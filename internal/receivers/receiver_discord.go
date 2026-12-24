package receivers

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"mime/multipart"
	"net/http"
	"net/url"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/filters"
	log "github.com/sirupsen/logrus"
)

const (

	// Discord's limits. One embed with a title and description stays under
	// the 6000 allowed for all of an embed's text.
	MaxContent     = 2000
	maxTitle       = 256
	maxDescription = 4096
)

// truncate shortens text so that it and suffix fit in max, counted in UTF-16
// units, and closes a code block the cut would leave open.
func truncate(text, suffix string, max int) string {
	if Utf16Len(text)+Utf16Len(suffix) <= max {
		return text + suffix
	}
	const closeFence, ellipsis = "\n```", "…"
	if suffix != "" {
		suffix = "\n" + suffix
	}
	room := max - Utf16Len(closeFence+ellipsis+suffix)
	end := 0
	for i, r := range text {
		if room -= utf16.RuneLen(r); room < 0 {
			break
		}
		end = i + utf8.RuneLen(r)
	}
	// Drop backticks at the cut, so that half a fence is not left behind.
	text = strings.TrimRight(text[:end], "`")
	if strings.Count(text, "```")%2 != 0 {
		text += closeFence
	}
	return text + ellipsis + suffix
}

func Utf16Len(s string) (n int) {
	for _, r := range s {
		n += utf16.RuneLen(r)
	}
	return n
}

// Longest a send waits for Discord's rate limit before giving up.
const discordMaxWait = time.Minute

// discordBucket is the rate limit of one webhook.
type discordBucket struct {
	lock         sync.Mutex
	blockedUntil time.Time
	// Discord answered 404: the webhook was deleted. This is what it said.
	gone error
}

// There is one discordBucket per webhook URL.
type discordKey string

// DiscordWait sleeps unless the program is stopping or stop is closed. Tests
// replace it.
var DiscordWait = func(d time.Duration, stop <-chan struct{}) error {
	select {
	case <-time.After(d):
		return nil
	case <-core.Shutdown().Done():
		return &core.PendingError{Err: core.Shutdown().Err()}
	case <-stop:
		return &core.PendingError{Err: errors.New("stopped while waiting for Discord's rate limit")}
	}
}

// postToDiscord sends req no faster than the webhook's rate limit headers
// allow. Sends to one webhook take turns.
// shortcut: each webhook is paced on its own; a global limit is only seen as a
// 429 per webhook.
func postToDiscord(s *core.Store, req *http.Request, stop <-chan struct{}) (reply []byte, err error) {
	bucket := core.Keep(s, discordKey(req.URL.String()), func() *discordBucket { return &discordBucket{} })
	bucket.lock.Lock()
	defer bucket.lock.Unlock()
	if bucket.gone != nil {
		return nil, saidError{bucket.gone}
	}

	if wait := time.Until(bucket.blockedUntil); wait > discordMaxWait {
		return nil, &core.RetriableError{Err: errors.New("rate limited by Discord"), RetryAfter: wait}
	} else if wait > 0 {
		if err := DiscordWait(wait, stop); err != nil {
			return nil, err
		}
	}

	reply, header, err := core.DoRequest(req, core.ReplyLimit)
	if header == nil {
		return nil, err
	}
	var status *core.StatusError
	if errors.As(err, &status) && status.Code == http.StatusNotFound {
		bucket.gone = err
		log.Error(core.Attention("a Discord webhook no longer exists, not sending to it again until restarted"))
		return nil, err
	}
	resetAfter := core.HeaderWait(header, "X-RateLimit-Reset-After", time.Second)
	if status != nil && status.Code == http.StatusTooManyRequests {
		retryAfter := core.HeaderWait(header, "Retry-After", time.Second)
		if retryAfter == 0 {
			retryAfter = resetAfter
		}
		bucket.blockedUntil = time.Now().Add(retryAfter)
		return nil, &core.RetriableError{Err: err, RetryAfter: retryAfter}
	}
	if header.Get("X-RateLimit-Remaining") == "0" {
		bucket.blockedUntil = time.Now().Add(resetAfter)
	}
	// Posted already, so sending it again would post it twice.
	var unread *core.ReplyError
	if errors.As(err, &unread) {
		log.Warn(core.Attention("Discord took a post, but its ID could not be read: %v", err))
		return nil, nil
	}
	return reply, err
}

type DiscordReceiver struct {
	core.PublicPosting
	core.PublicationDelay
	StaticMap
	// Full URL to the Discord webhook for a channel (edit a channel in the Discord UI for the option to create a webhook).
	URL string `jsonschema:"required" default:"https://discord.com/api/webhooks/1234321/unique_id1234" secret:"true" sendsto:"true"`
	// Should an embed be sent instead of a simpler message?
	Embed bool `jsonschema:"default=false" default:"true"`
	// Color the embed red for an aircraft that is declaring an emergency or squawking 7500, 7600 or 7700, in place of any other color. Needs Embed and an ADS-B annotator.
	HighlightEmergency bool `json:",omitempty" jsonschema:"default=false" default:"false"`
	// ID of a role to ping for such a message, with HighlightEmergency.
	EmergencyRoleID string `json:",omitempty"`
	// Pick one or more fields that deterministically determines the embed color
	EmbedColorFacetFields []string `default:"[ACARSProcessor.TailCode]"`
	// Pick a numeric field that sets the embed color on a gradient from 1 to 100. Fractions are rounded and values outside the range count as 1 or 100. No color is taken from a missing or non-numeric field
	EmbedColorGradientField string `default:"ACARSProcessor.AircraftDistanceNm"`
	// The colors of the EmbedColorGradientField gradient, each with R, G and B from 0 to 255. They are spread evenly from value 1 to value 100 and the colors between are mixed; a single color is used for every value. Unset uses the built-in gradient from blue through purple, amber and orange to pink.
	EmbedColorGradientSteps []core.Color
	// Surround fields with message content with backticks so they are monospaced and stand out. Only without MessageGoTemplate; in a template use `code`.
	FormatText bool `jsonschema:"default=false" default:"true"`
	// Add Discord-specific formatting to show human-readable instants from timestamps. Only without MessageGoTemplate; in a template use `ts`.
	FormatTimestamps bool `jsonschema:"default=false" default:"true"`
	// How FormatTimestamps shows a time: R (in 5 minutes), f (date and time) or F (with the weekday)
	TimestampStyle string `json:",omitempty" jsonschema:"default=R,enum=R,enum=f,enum=F" default:"R"`
	// Go template for the message, used instead of the list of fields. Insert fields like this: `{{ index . "ACARSProcessor.TailCode" }}`. Functions: json, trunc, default, code, ts, formatTime and footer. Embed and the embed color options still apply.
	MessageGoTemplate string `jsonschema:"example=New message from aircraft! Message is {{ index . \"ACARSProcessor.MessageText\" }}" default:"New message from aircraft! Message is: {{ index . \"ACARSProcessor.MessageText\" }}"`
}

type DiscordWebhookMessage struct {
	Content         string                 `json:"content,omitempty"`
	Embeds          []DiscordEmbed         `json:"embeds,omitempty"`
	AllowedMentions DiscordAllowedMentions `json:"allowed_mentions"`
}

// DiscordAllowedMentions lists who a message may ping.
type DiscordAllowedMentions struct {
	Parse []string `json:"parse"`
	Roles []string `json:"roles,omitempty"`
}

const DiscordRed = 0xff0000

type DiscordEmbed struct {
	Title       string            `json:"title,omitempty"`
	Description string            `json:"description,omitempty"`
	URL         string            `json:"url,omitempty"`
	Color       int               `json:"color,omitempty"`
	Thumbnail   *DiscordThumbnail `json:"thumbnail,omitempty"`
	Fields      []DiscordField    `json:"fields,omitempty"`
	Image       *DiscordThumbnail `json:"image,omitempty"`
	Footer      *DiscordFooter    `json:"footer,omitempty"`
}

type DiscordFooter struct {
	Text string `json:"text"`
}

type DiscordField struct {
	Name   string `json:"name"`
	Value  string `json:"value"`
	Inline bool   `json:"inline,omitempty"`
}

type DiscordThumbnail struct {
	URL string `json:"url,omitempty"`
}

var (
	textFieldPattern      = regexp.MustCompile(`[Tt]ext$`)
	linkFieldPattern      = regexp.MustCompile(`[Ll]ink$`)
	thumbnailFieldPattern = regexp.MustCompile(`[Tt]humbnail[Ll]ink$`)
	linkPrefixPattern     = regexp.MustCompile(`^.*[._]`)
	jsonFieldPattern      = regexp.MustCompile(`\.(Libacars|ARINC622|XID|X25)$`)
)

// The fields holding a Unix time in seconds.
var secondsFields = map[string]bool{
	core.ACARSProcessorPrefix + "UnixTimestamp": true,
	"ACARSMessage.Timestamp":                    true,
	"VDLM2Message.VDL2.Timestamp.UnixTimestamp": true,
	"ADSBExchangeAnnotator.APITimestamp":        true,
}

// listRank orders the field list: common fields, then annotators', then the
// source's own, then the decoded JSON, which is long.
func listRank(key string) int {
	switch {
	case jsonFieldPattern.MatchString(key):
		return 3
	case strings.HasPrefix(key, "ACARSMessage."), strings.HasPrefix(key, "VDLM2Message."):
		return 2
	case strings.HasPrefix(key, core.ACARSProcessorPrefix):
		return 0
	}
	return 1
}

func (d DiscordReceiver) Name() string {
	return reflect.TypeOf(d).Name()
}

func (d DiscordReceiver) Info() core.ModuleInfo {
	info := core.ModuleInfo{
		Block:     "Discord",
		Required:  []string{"URL"},
		Addresses: []core.TextSetting{{Name: "URL", Value: d.URL}, {Name: "MapURL", Value: d.MapURL}},
		Templates: []core.TemplateSetting{{TextSetting: core.TextSetting{Name: "MessageGoTemplate", Value: d.MessageGoTemplate}}},
		Fields: []core.FieldSetting{
			{Name: "EmbedColorFacetFields", Fields: d.EmbedColorFacetFields},
			{Name: "EmbedColorGradientField", Fields: []string{d.EmbedColorGradientField}},
		},
	}
	info.Problems = d.mapProblems(info.Block)
	if strings.Trim(d.EmergencyRoleID, "0123456789") != "" {
		info.Problems = append(info.Problems, fmt.Errorf("%s: EmergencyRoleID is not a role ID, which is a number", info.Block))
	}
	if !d.Embed && d.HighlightEmergency && d.EmergencyRoleID == "" {
		info.Problems = append(info.Problems, fmt.Errorf("%s: HighlightEmergency does nothing without Embed or EmergencyRoleID", info.Block))
	}
	if v := d.TimestampStyle; v != "" && !slices.Contains(timestampStyles, v) {
		info.Problems = append(info.Problems, fmt.Errorf("%s: TimestampStyle %q is not one of %s", info.Block, v, strings.Join(timestampStyles, ", ")))
	}
	return info
}

func (d *DiscordReceiver) Secrets() []core.SecretSetting {
	return []core.SecretSetting{{Name: "URL", Value: &d.URL}, {Name: "MapURL", Value: &d.MapURL}}
}

// Discord's ways of showing a time: relative, short and long.
var timestampStyles = []string{"R", "f", "F"}

func (f DiscordReceiver) Configured() bool {
	return f.URL != ""
}

func (d DiscordReceiver) Send(s *core.Store, delivery core.Delivery) (string, error) {
	if d.URL == "" {
		return "", errors.New("no Discord webhook URL specified")
	}
	m := delivery.Message

	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}

	sort.Strings(keys)
	var embeds []DiscordEmbed
	var title, content, signature string
	if d.MessageGoTemplate != "" {
		var err error
		if content, err = core.RenderTemplate(d.Name(), d.MessageGoTemplate, m); err != nil {
			return "", err
		}
	} else {
		ordered := slices.Clone(keys)
		// A renamed field is in the message twice; list it once. keys has both,
		// so that the embed options can still name the old one.
		for name, old := range core.RenamedFields {
			if _, both := m[name]; both {
				ordered = slices.DeleteFunc(ordered, func(k string) bool { return k == old })
			}
		}
		slices.SortStableFunc(ordered, func(a, b string) int {
			return listRank(a) - listRank(b)
		})
		for _, key := range ordered {
			v := m[key]
			text := core.AsText(v)
			if text == "" {
				continue
			}
			// Break up backticks so the text cannot open or close a fence.
			text = strings.ReplaceAll(text, "``", "`\u200b`")
			// And a link, so that the text cannot hide an address behind a word.
			text = strings.ReplaceAll(text, "](", "]\u200b(")
			switch {
			case d.FormatText && textFieldPattern.MatchString(key):
				text = "```" + text + "```"
			case linkFieldPattern.MatchString(key):
				///////////////////////// kawaii ^.*
				linkType := linkPrefixPattern.ReplaceAllString(key, "")
				// A link with no words cannot be seen, so that is left an address.
				if linkType = strings.TrimSuffix(linkType, "Link"); linkType != "" {
					text = fmt.Sprintf("[%s](%s)", linkType, text)
				}
			case secondsFields[key]:
				if seconds, ok := core.ToFloat(v); ok {
					text = strconv.FormatInt(int64(math.Floor(seconds)), 10)
					if d.FormatTimestamps {
						style := d.TimestampStyle
						if style == "" {
							style = "R"
						}
						text = core.DiscordTimestamp(seconds, style)
					}
				}
			}
			content = fmt.Sprintf("%s**%s**: %s\n", content, key, text)
		}
		signature = core.Footer
	}
	if d.Embed {
		var url, transmitter, thumbnail, embedColorString string
		var embedColorValue int
		var haveColorValue bool

		for _, key := range keys {
			v := fmt.Sprintf("%v", m[key])
			if thumbnailFieldPattern.MatchString(key) {
				thumbnail = v
			}
			if slices.Contains(d.EmbedColorFacetFields, key) {
				embedColorString = embedColorString + v
			}
			if key == d.EmbedColorGradientField {
				if value, ok := core.ToFloat(m[key]); ok {
					embedColorValue = int(math.Round(min(max(value, 1), 100)))
					haveColorValue = true
				} else {
					log.Debug(core.Aside("%s: %s is not a number, no gradient color", d.Name(), key))
				}
			}
		}

		var color int
		if d.EmbedColorFacetFields != nil {
			color = core.RgbForString(embedColorString)
		}
		if haveColorValue {
			color = core.RgbForInt(embedColorValue, d.EmbedColorGradientSteps)
		}
		var image *DiscordThumbnail
		var footer *DiscordFooter
		if thumbnail != "" {
			image = &DiscordThumbnail{URL: thumbnail}
			// planespotters.net wants its photo credited in words beside it.
			credit := core.GetAPMessageCommonFieldAsString(m, "ImageCredit")
			if credit != "" && thumbnail == core.GetAPMessageCommonFieldAsString(m, "ThumbnailLink") {
				footer = &DiscordFooter{Text: "Photo: " + credit}
			}
		}
		if from := core.GetAPMessageCommonFieldAsString(m, "From"); from != "" {
			transmitter = " from " + from
		}
		var mapImage *DiscordThumbnail
		if address, _ := d.MapFor(delivery); address != "" {
			mapImage = &DiscordThumbnail{URL: address}
		}
		embeds = append(embeds, DiscordEmbed{
			Image:       mapImage,
			Title:       truncate("ACARS Message"+transmitter, "", maxTitle),
			Description: truncate(content, signature, maxDescription),
			Color:       color,
			URL:         url,
			Thumbnail:   image,
			Footer:      footer,
		})
		content, signature = "", ""
	}
	// "Plain" message
	if !d.Embed {
		title = "# ACARS Message\n"
	}
	// The text comes from the radio: ping nobody. Empty, not nil, so that it
	// is sent as [] and not null.
	mentions := DiscordAllowedMentions{Parse: []string{}}
	if emergency, _ := filters.EmergencyStatus(m); emergency && d.HighlightEmergency {
		for i := range embeds {
			embeds[i].Color = DiscordRed
		}
		if d.EmergencyRoleID != "" {
			title = "<@&" + d.EmergencyRoleID + ">\n" + title
			mentions.Roles = []string{d.EmergencyRoleID}
		}
	}
	// One post holds only maxContent: a longer text also goes as a file.
	var attached string
	if full := title + content + signature; !d.Embed && Utf16Len(full) > MaxContent {
		attached = full
	}
	message := DiscordWebhookMessage{
		Content: truncate(title+content, signature, MaxContent),
		// This will be an empty slice if embeds are not enabled
		Embeds:          embeds,
		AllowedMentions: mentions,
	}

	body, contentType, err := discordBody(message, attached)
	if err != nil {
		return "", err
	}
	// Discord only says what the post's ID is when asked to wait for it.
	address, err := DiscordURL(d.URL, "", url.Values{"wait": {"true"}})
	if err != nil {
		return "", err
	}
	req, err := core.NewRequestFor(delivery.Ref, "POST", address, body)
	if err != nil {
		return "", err
	}
	req.Header.Add("Content-Type", contentType)

	log.Debug(core.Aside("%s: calling receiver", d.Name()))
	reply, err := postToDiscord(s, req, delivery.Stop)
	if err != nil {
		return "", err
	}
	var posted struct {
		ID string `json:"id"`
	}
	// A reply without an ID is still a post; it just cannot be taken down.
	_ = json.Unmarshal(reply, &posted)
	return posted.ID, nil
}

// discordBody is the body of a webhook post and its Content-Type: the message
// as JSON, or, with text to attach, a form holding both.
func discordBody(message DiscordWebhookMessage, attached string) (*bytes.Buffer, string, error) {
	payload, err := json.Marshal(message)
	if err != nil {
		return nil, "", err
	}
	if attached == "" {
		return bytes.NewBuffer(payload), "application/json", nil
	}
	body := &bytes.Buffer{}
	form := multipart.NewWriter(body)
	if err := form.WriteField("payload_json", string(payload)); err != nil {
		return nil, "", err
	}
	file, err := form.CreateFormFile("files[0]", "message.txt")
	if err != nil {
		return nil, "", err
	}
	if _, err := io.WriteString(file, attached); err != nil {
		return nil, "", err
	}
	if err := form.Close(); err != nil {
		return nil, "", err
	}
	return body, form.FormDataContentType(), nil
}

// DiscordURL adds a path and parameters to a webhook URL, which may have some
// of its own, such as thread_id.
func DiscordURL(webhook, path string, add url.Values) (string, error) {
	u, err := url.Parse(webhook)
	if err != nil {
		// The reason may quote part of the URL.
		return "", errors.New("invalid URL")
	}
	u = u.JoinPath(path) // #nosec G125 -- "" or messages/ and a number
	query := u.Query()
	for name, values := range add {
		query[name] = values
	}
	u.RawQuery = query.Encode()
	return u.String(), nil
}

// Delete takes down a message the webhook posted.
func (d DiscordReceiver) Delete(_ *core.Store, postID string) error {
	// Discord's IDs are numbers; anything else could change the path.
	if _, err := strconv.ParseUint(postID, 10, 64); err != nil {
		return fmt.Errorf("%q is not a Discord message ID", postID)
	}
	address, err := DiscordURL(d.URL, "messages/"+postID, nil)
	if err != nil {
		return err
	}
	req, err := core.NewRequest(http.MethodDelete, address, nil)
	if err != nil {
		return err
	}
	_, _, err = core.DoRequest(req, core.ReplyLimit)
	return err
}
