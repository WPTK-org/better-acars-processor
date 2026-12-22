package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"text/template"
	"unicode/utf16"
	"unicode/utf8"

	hue "codeberg.org/tyzbit/huenique"
	log "github.com/sirupsen/logrus"
)

const (
	defaultEmbedColor = "1150122" // cyan, base 10
	footer            = "-# Message generated with [better-acars-processor](<https://github.com/WPTK-org/better-acars-processor>)"

	// Discord's limits. One embed with a title and description stays under
	// the 6000 allowed for all of an embed's text.
	maxContent     = 2000
	maxTitle       = 256
	maxDescription = 4096
)

// truncate shortens text so that it and suffix fit in max, counted in UTF-16
// units, and closes a code block the cut would leave open.
func truncate(text, suffix string, max int) string {
	if utf16Len(text)+utf16Len(suffix) <= max {
		return text + suffix
	}
	const closeFence, ellipsis = "\n```", "…"
	if suffix != "" {
		suffix = "\n" + suffix
	}
	room := max - utf16Len(closeFence+ellipsis+suffix)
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

func utf16Len(s string) (n int) {
	for _, r := range s {
		n += utf16.RuneLen(r)
	}
	return n
}

type DiscordReceiver struct {
	Module
	Receiver
	// Full URL to the Discord webhook for a channel (edit a channel in the Discord UI for the option to create a webhook).
	URL string `jsonschema:"required" default:"https://discord.com/api/webhooks/1234321/unique_id1234"`
	// Should an embed be sent instead of a simpler message?
	Embed bool `jsonschema:"default=true" default:"true"`
	// Pick one or more fields that deterministically determines the embed color
	EmbedColorFacetFields []string `default:"[acarsAircraftTailCode]"`
	// Pick one or more fields that determines the embed color according to this field, which should be an integer between 1 and 100
	EmbedColorGradientField string `default:"ACARSMessage.SignaldBm"`
	// An array of colors that corresponds with EmbedColorGradientField values
	EmbedColorGradientSteps []hue.Color `default:"{{R:0,G:100,B:0}}"`
	// Surround fields with message content with backticks so they are monospaced and stand out.
	FormatText bool `jsonschema:"default=true" default:"true"`
	// Add Discord-specific formatting to show human-readable instants from timestamps
	FormatTimestamps bool `jsonschema:"default=true" default:"true"`
	// Go template for the message. Insert fields like this: `{{ index . "ACARSProcessor.TailCode" }}`
	MessageGoTemplate string `jsonschema:"example=New message from aircraft! Message is {{ index . \"ACARSProcessor.MessageText\" }}" default:"New message from aircraft! Message is: {{ index . \"ACARSMessage.MessageText\" }}"`
}

type DiscordWebhookMessage struct {
	Content         string                 `json:"content,omitempty"`
	Embeds          []DiscordEmbed         `json:"embeds,omitempty"`
	AllowedMentions DiscordAllowedMentions `json:"allowed_mentions"`
}

// DiscordAllowedMentions lists who a message may ping.
type DiscordAllowedMentions struct {
	Parse []string `json:"parse"`
}

type DiscordEmbed struct {
	Title       string           `json:"title,omitempty"`
	Description string           `json:"description,omitempty"`
	URL         string           `json:"url,omitempty"`
	Color       string           `json:"color,omitempty"`
	Thumbnail   DiscordThumbnail `json:"thumbnail,omitempty"`
	Fields      []DiscordField   `json:"fields"`
}

type DiscordField struct {
	Name   string `json:"name"`
	Value  string `json:"value"`
	Inline bool   `json:"inline,omitempty"`
}

type DiscordThumbnail struct {
	URL string `json:"url,omitempty"`
}

func (d DiscordReceiver) Name() string {
	return reflect.TypeOf(d).Name()
}

func (f DiscordReceiver) Configured() bool {
	return !reflect.DeepEqual(f, DiscordReceiver{})
}

func (f DiscordReceiver) GetDefaultFields() (s []string) {
	for f := range FormatAsAPMessage(DiscordReceiver{}, "") {
		s = append(s, f)
	}
	sort.Strings(s)
	return s
}

func (d DiscordReceiver) Send(m APMessage) error {
	if d.URL == "" {
		return fmt.Errorf("Discord webhook URL not specified")
	}

	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}

	sort.Strings(keys)
	buff := bytes.Buffer{}
	r, _ := regexp.Compile(".*[Tt]ext$")
	l, _ := regexp.Compile(".*[Ll]ink$")
	ts, _ := regexp.Compile(".*[Tt]imestamp$")
	var embeds []DiscordEmbed
	var title, content, signature string
	if d.MessageGoTemplate != "" {
		t := template.New(d.Name())
		tp, err := t.Parse(d.MessageGoTemplate)
		if err != nil {
			return err
		}
		b := bytes.Buffer{}
		err = tp.Execute(&b, m)
		if err != nil {
			return err
		}
		br, err := io.ReadAll(&b)
		if err != nil {
			return err
		}
		content = string(br)
	} else {
		for _, key := range keys {
			textField := r.MatchString(key)
			linkField := l.MatchString(key)
			v := m[key]
			if d.FormatText &&
				v != "" && textField {
				// Break up backticks so the text cannot close the fence.
				text := strings.ReplaceAll(fmt.Sprintf("%v", v), "``", "`\u200b`")
				v = fmt.Sprintf("```%s```", text)
			}
			if linkField && v != "" {
				///////////////////////// kawaii ^.*
				re := regexp.MustCompile(`^.*[._]`)
				linkType := re.ReplaceAllString(key, "")
				linkType = strings.TrimSuffix(linkType, "Link")
				v = fmt.Sprintf("[%s](%s)", linkType, v)
			}
			if ts.MatchString(key) {
				if key == "ACARSMessage.Timestamp" {
					v = fmt.Sprintf("%0.f", v.(float64))
				} else {
					v = fmt.Sprintf("%d", v.(int64))
				}
				if d.FormatTimestamps {
					v = fmt.Sprintf("<t:%s:R>", v)
				}
			}
			content = fmt.Sprintf("%s**%s**: %v\n", content, key, v)
		}
		signature = footer
	}
	if d.Embed {
		var url, transmitter, thumbnail, embedColorString string
		var embedColorValue int

		for _, key := range keys {
			v := fmt.Sprintf("%v", m[key])
			if ts, _ := regexp.Compile(".*[Ff]light[Nn]umber$"); ts.Match([]byte(key)) {
				transmitter = " from " + AircraftOrTower(v)
			}
			if ts, _ := regexp.Compile(".*[Tt]humbnail[Ll]ink$"); ts.Match([]byte(key)) {
				thumbnail = v
			}
			if ts, _ := regexp.Compile(".*[Ff]rom$"); ts.Match([]byte(key)) {
				transmitter = " from " + v
			}
			if slices.Contains(d.EmbedColorFacetFields, key) {
				embedColorString = embedColorString + v
			}
			if key == d.EmbedColorGradientField {
				var value int
				var err error
				// The value might be string cast it to an int
				if _, ok := m[key].(int); !ok {
					value, err = strconv.Atoi(m[key].(string))
					if err != nil {
						return fmt.Errorf("%w, field needs to be a number", err)
					}
				} else {
					value = m[key].(int)
				}
				embedColorValue = value
			}
		}

		var color string
		if d.EmbedColorFacetFields != nil {
			color = fmt.Sprintf("%d", hue.GetRGBValueForString(embedColorString))
		}
		if embedColorValue != 0 {
			color = fmt.Sprintf("%d", hue.PickRGBValueForInt(embedColorValue))
		}
		embeds = append(embeds, DiscordEmbed{
			Title:       truncate("ACARS Message"+transmitter, "", maxTitle),
			Description: truncate(content, signature, maxDescription),
			Color:       color,
			URL:         url,
			Thumbnail: DiscordThumbnail{
				URL: thumbnail,
			},
		})
		content, signature = "", ""
	}
	// "Plain" message
	if !d.Embed {
		title = "# ACARS Message\n"
	}
	message := DiscordWebhookMessage{
		Content: truncate(title+content, signature, maxContent),
		// This will be an empty slice if embeds are not enabled
		Embeds: embeds,
		// The text comes from the radio: ping nobody. Empty, not nil, so
		// that it is sent as [] and not null.
		AllowedMentions: DiscordAllowedMentions{Parse: []string{}},
	}

	err := json.NewEncoder(&buff).Encode(message)
	if err != nil {
		return err
	}
	req, err := newRequest("POST", d.URL, &buff)
	if err != nil {
		return err
	}
	// Hardcoded for now because most webhooks will be JSON
	req.Header.Add("Content-Type", "application/json")

	log.Debug(Aside("%s: calling receiver", d.Name()))
	_, _, err = doRequest(req, replyLimit)
	return err
}
