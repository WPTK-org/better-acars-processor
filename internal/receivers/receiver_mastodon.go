package receivers

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/mattn/go-mastodon"
	log "github.com/sirupsen/logrus"
)

type MastodonReceiver struct {
	core.PublicPosting
	core.PublicationDelay
	StaticMap
	// Full URL to the Mastodon server
	Server string `jsonschema:"required,example=https://mastodon.social,default=https://mastodon.social" default:"https://mastodon.social" sendsto:"true"`
	// Get this from your Mastodon server
	ClientID string `jsonschema:"required,default=Get this from your Mastodon server" default:"1f2a3c4e-9b83736f" secret:"true"`
	// Get this from your Mastodon server
	ClientSecret string `jsonschema:"required,default=Get this from your Mastodon server" default:"1f2a3c4e-9b83736f" secret:"true"`
	// Get this from your Mastodon server
	AccessToken string `jsonschema:"required,default=Get this from your Mastodon server" default:"1f2a3c4e-9b83736f" secret:"true"`
	// Visibility for posts. MUST BE ONE OF: public,unlisted,private,direct
	Visibility string `jsonschema:"required,enum=public,enum=unlisted,enum=private,enum=direct,default=unlisted" default:"unlisted"`
	// Longest post the server takes, in characters; a longer one is cut. A web address counts as 23. Unset means 500.
	MaxCharacters int `json:",omitempty" jsonschema:"default=500,minimum=0" default:"500"`
	// Go template for the post. Insert fields like this: `{{ index . "ACARSProcessor.TailCode" }}`. Unset sends the tail code and the text.
	PostGoTemplate string `json:",omitempty" jsonschema:"example=New message from aircraft! Message is {{ index . \"ACARSProcessor.MessageText\" }}" default:"New message from aircraft! Message is: {{ index . \"ACARSProcessor.MessageText\" }}"`
}

func (mr MastodonReceiver) Name() string {
	return reflect.TypeOf(mr).Name()
}

func (mr MastodonReceiver) Info() core.ModuleInfo {
	info := core.ModuleInfo{
		Block:     "Mastodon",
		Required:  []string{"Server", "AccessToken"},
		Addresses: []core.TextSetting{{Name: "Server", Value: mr.Server}, {Name: "MapURL", Value: mr.MapURL}},
		Templates: []core.TemplateSetting{{TextSetting: core.TextSetting{Name: "PostGoTemplate", Value: mr.PostGoTemplate}}},
	}
	info.Problems = mr.mapProblems(info.Block)
	if n := mr.MaxCharacters; n < 0 {
		info.Problems = append(info.Problems, fmt.Errorf("%s: MaxCharacters: %d is negative", info.Block, n))
	}
	if v := mr.Visibility; v != "" && !slices.Contains(mastodonVisibilities, v) {
		info.Problems = append(info.Problems, fmt.Errorf("%s: Visibility %q is not one of %s", info.Block, v, strings.Join(mastodonVisibilities, ", ")))
	}
	return info
}

func (mr *MastodonReceiver) Secrets() []core.SecretSetting {
	return []core.SecretSetting{{Name: "ClientID", Value: &mr.ClientID}, {Name: "ClientSecret", Value: &mr.ClientSecret}, {Name: "AccessToken", Value: &mr.AccessToken}, {Name: "MapURL", Value: &mr.MapURL}}
}

// Without a Visibility the account's own default applies, which may be public.
func (mr *MastodonReceiver) SetDefaults() {
	if mr.Server != "" {
		core.SetIfUnset(&mr.Visibility, "unlisted")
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

var mastodonID = regexp.MustCompile(`^[0-9A-Za-z]+$`)

var (
	linkStart = regexp.MustCompile(`^[Hh][Tt][Tt][Pp][Ss]?://`)
	linkNext  = regexp.MustCompile(`[Hh][Tt][Tt][Pp][Ss]?://|\s`)
	// The host and port of a link, and the host's last label.
	linkHost = regexp.MustCompile(`^[Hh][Tt][Tt][Pp][Ss]?://((?:[A-Za-z0-9]+(?:-[A-Za-z0-9]+)*\.){1,4}([A-Za-z]+))(?::([0-9]{1,5}))?`)
	// A path or query, ending where no server drops a character.
	linkPath = regexp.MustCompile(`^[/?](?:[A-Za-z0-9_.~%=&?#+/-]*[A-Za-z0-9/])?`)
	// What may follow a host that has no path.
	linkHostEnd = regexp.MustCompile(`^(?:[/?]|[.,;:!)"'…]*(?:\s|$))`)
)

// linkEndings are the last labels of hosts that are counted as links. Mastodon
// knows many more.
// shortcut: a link to another one counts as written, which only cuts a post
// sooner; add it here when that matters.
var linkEndings = strings.Fields("com org net edu gov info app dev social lol live online xyz io uk de fr nl be ch at se no dk fi es it pt pl cz ie us ca au nz jp br in me tv co eu")

// The longest link Mastodon takes for one, with room to spare.
const mastodonLongestLink = 4000

// certainLink is the length of the link text starts with that every Mastodon
// release counts as 23, 0 if that is not sure. It follows what both its old
// link finder (twitter-text) and its new one (UTS #58) take for a link, and is
// narrower than either.
func certainLink(text string) int {
	if i := strings.IndexFunc(text, unicode.IsSpace); i > mastodonLongestLink || i < 0 && len(text) > mastodonLongestLink {
		return 0
	}
	found := linkHost.FindStringSubmatch(text)
	if found == nil {
		return 0
	}
	length, host, ending := len(found[0]), found[1], strings.ToLower(found[2])
	labels := strings.Split(host, ".")
	if len(host) > 253 || !slices.Contains(linkEndings, ending) || slices.ContainsFunc(labels, func(l string) bool { return len(l) > 63 }) {
		return 0
	}
	// twitter-text takes t.co only with a path of letters and digits.
	if strings.EqualFold(host, "t.co") {
		return 0
	}
	// co.uk and the like are no one's host.
	if len(labels) == 2 && len(ending) == 2 && slices.Contains([]string{"ac", "co", "com", "edu", "gov", "net", "org"}, strings.ToLower(labels[0])) {
		return 0
	}
	if port, err := strconv.Atoi(found[3]); found[3] != "" && (err != nil || port < 1 || port > 65535) {
		return 0
	}
	if !linkHostEnd.MatchString(text[length:]) {
		return 0
	}
	return length + len(linkPath.FindString(text[length:]))
}

// linkAt reads the link, or what looks like one, at status[i:]: the bytes it
// takes and what it counts. size is 0 where there is none.
func linkAt(status string, i int) (size, counts int) {
	rest := status[i:]
	scheme := linkStart.FindString(rest)
	if scheme == "" {
		return 0, 0
	}
	// Servers only find a link after a space or at the start, to be sure.
	if i == 0 || strings.IndexByte(" \t\r\n", status[i-1]) >= 0 {
		if size = certainLink(rest); size > 0 {
			return size, mastodonLinkLength
		}
	}
	// It may or may not be a link: count whichever is more.
	size = len(rest)
	if next := linkNext.FindStringIndex(rest[len(scheme):]); next != nil {
		size = len(scheme) + next[0]
	}
	return size, max(utf8.RuneCountInString(rest[:size]), mastodonLinkLength)
}

// nextPiece reads what is never cut apart at status[i:], a character or a
// link with all that is stuck to it: the bytes it takes and what it counts.
func nextPiece(status string, i int) (size, counts int) {
	if !linkStart.MatchString(status[i:]) {
		_, size = utf8.DecodeRuneInString(status[i:])
		return size, 1
	}
	end := len(status)
	if space := strings.IndexFunc(status[i:], unicode.IsSpace); space >= 0 {
		end = i + space
	}
	for j := i; j < end; {
		part, count := linkAt(status, j)
		if part == 0 {
			_, part = utf8.DecodeRuneInString(status[j:])
			count = 1
		}
		j += part
		counts += count
	}
	return end - i, counts
}

// mastodonLength is how long Mastodon counts a post to be, or longer. It counts
// characters, where Mastodon counts what looks like one.
func mastodonLength(status string) (length int) {
	for i := 0; i < len(status); {
		size, counts := nextPiece(status, i)
		i += size
		length += counts
	}
	return length
}

// fitStatus cuts a post to limit characters as Mastodon counts them, between
// characters and without leaving part of a link.
func fitStatus(status string, limit int) string {
	if mastodonLength(status) <= limit {
		return status
	}
	// Where the cut is, with room for the ellipsis.
	length, cut := 0, 0
	for cut < len(status) {
		size, counts := nextPiece(status, cut)
		if length += counts; length > limit-1 {
			break
		}
		cut += size
	}
	return status[:cut] + "…"
}

// withoutMentions copies m with a zero-width space after every @ in its text,
// so that what came over the radio cannot mention an account.
func withoutMentions(m core.APMessage) core.APMessage {
	return core.MapText(m, func(text string) string { return strings.ReplaceAll(text, "@", "@\u200b") })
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
	mstdn.Client = *core.HTTPClient
	mstdn.Transport = core.RefuseRateLimits{}
	mstdn.UserAgent = core.WebhookUserAgent
	return mstdn, nil
}

func (mr MastodonReceiver) Send(_ *core.Store, d core.Delivery) (string, error) {
	mstdn, err := mr.client()
	if err != nil {
		return "", err
	}
	status, err := core.RenderTemplate(mr.Name(), cmp.Or(mr.PostGoTemplate, core.DefaultTextTemplate), withoutMentions(d.Message))
	if err != nil {
		return "", err
	}
	toot := mastodon.Toot{
		Status:     fitStatus(status, cmp.Or(mr.MaxCharacters, mastodonCharacters)),
		Visibility: mr.Visibility,
	}
	log.Debug(core.Aside("%s: calling receiver", mr.Name()))
	if address, position := mr.MapFor(d.Message); address != "" {
		// Its own limit, so that a slow map server cannot cost the post.
		mapContext, done := context.WithTimeout(core.WithSendRef(core.Shutdown(), d.Ref), MapTimeout)
		id, err := uploadMap(mapContext, mstdn, address, position)
		done()
		if err != nil {
			log.Warn(core.Attention("%s: posting without a map: %v", mr.Name(), err))
		} else {
			toot.MediaIDs = []mastodon.ID{id}
		}
	}
	ctx, cancel := context.WithTimeout(core.WithSendRef(core.Shutdown(), d.Ref), 2*core.HTTPTimeout)
	defer cancel()
	post, err := mstdn.PostStatus(ctx, &toot)
	if err != nil {
		return "", fmt.Errorf("posting failed, err: %w", core.RedactError(err))
	}
	return string(post.ID), nil
}

// uploadMap fetches the map at address and uploads it, to go with a post.
func uploadMap(ctx context.Context, mstdn *mastodon.Client, address, position string) (mastodon.ID, error) {
	req, err := core.NewRequest(http.MethodGet, address, nil)
	if err != nil {
		return "", err
	}
	image, _, err := core.DoRequest(req.WithContext(ctx), mapImageLimit)
	if err != nil {
		return "", fmt.Errorf("fetching it: %w", err)
	}
	media, err := mstdn.UploadMediaFromMedia(ctx, &mastodon.Media{
		File:        bytes.NewReader(image),
		Description: "Map of the aircraft's position, " + position,
	})
	if err != nil {
		return "", fmt.Errorf("uploading it: %w", core.RedactError(err))
	}
	return media.ID, nil
}

// Delete takes down a status.
func (mr MastodonReceiver) Delete(_ *core.Store, postID string) error {
	// Mastodon's IDs are numbers, other servers use letters too; anything else
	// could change the path.
	if !mastodonID.MatchString(postID) {
		return fmt.Errorf("%q is not a Mastodon status ID", postID)
	}
	mstdn, err := mr.client()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(core.Shutdown(), 2*core.HTTPTimeout)
	defer cancel()
	if err := mstdn.DeleteStatus(ctx, mastodon.ID(postID)); err != nil {
		return fmt.Errorf("deleting failed, err: %w", core.RedactError(err))
	}
	return nil
}
