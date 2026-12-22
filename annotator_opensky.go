package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	openskyURL = "https://opensky-network.org/api"
	// Asking without a bounding box is taken to cost the most, 4 credits, of
	// the 400 a day without an account and 4,000 with one.
	openskyPerDayAnonymous = 400 / 4
	openskyPerDayAccount   = 4000 / 4
	openskyInterval        = time.Second
	openskyRetryHeader     = "X-Rate-Limit-Retry-After-Seconds"
)

// Where an API client gets its token, and the only domain the token is sent
// to. Tests replace both.
var (
	openskyTokenURL = "https://auth.opensky-network.org/auth/realms/opensky-network/protocol/openid-connect/token" //nolint:gosec // an address, not a credential
	openskyDomain   = "opensky-network.org"
)

// isOpenSky tells whether base is OpenSky's own, which alone may be sent the
// account's token.
func isOpenSky(base string) bool {
	u, err := url.Parse(base)
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == openskyDomain || strings.HasSuffix(host, "."+openskyDomain)
}

type OpenSkyAnnotator struct {
	// Look up the aircraft's position by its ICAO address at the OpenSky Network. Its terms allow non-profit research and education, not commercial use, and not passing the data on: read THIRD_PARTY_DATA.md first. Without an account about 100 aircraft a day can be asked about.
	Enabled bool `json:",omitempty" jsonschema:"required" default:"true"`
	// ID of an API client of your OpenSky account, for 1,000 aircraft a day.
	ClientID string `json:",omitempty"`
	// Secret of that API client.
	ClientSecret string `json:",omitempty"`
	// Geolocation to calculate the aircraft's distance from (LAT,LON).
	ReferenceGeolocation string `json:",omitempty" default:"35.6244416,139.7753782"`
	// Start even though a receiver is Public and would be sent OpenSky's data. Only with OpenSky's permission.
	AllowPublicRepost bool `json:",omitempty" jsonschema:"default=false" default:"false"`
	// Base URL, if not OpenSky's own. The account is not used for a host outside opensky-network.org.
	URL string `json:",omitempty"`
	// Only provide these fields to future steps.
	SelectedFields []string
}

func (a OpenSkyAnnotator) info() moduleInfo {
	info := moduleInfo{
		block:     "OpenSky",
		required:  []string{"Enabled"},
		addresses: []textSetting{{"URL", a.URL}},
		fields:    []fieldSetting{{"SelectedFields", a.SelectedFields}},
	}
	if (a.ClientID == "") != (a.ClientSecret == "") {
		info.problems = append(info.problems, errors.New("OpenSky: set both ClientID and ClientSecret, or neither"))
	}
	if a.ClientSecret != "" && a.URL != "" && !strings.HasPrefix(a.URL, "file:") && secureDownloadURL(a.URL) != nil {
		info.problems = append(info.problems, errors.New("OpenSky: URL must be https:// when a ClientSecret is set"))
	}
	if err := checkReference(info.block, a.ReferenceGeolocation); err != nil {
		info.problems = append(info.problems, err)
	}
	return info
}

func (a *OpenSkyAnnotator) secrets() []secretSetting {
	return []secretSetting{{"ClientID", &a.ClientID}, {"ClientSecret", &a.ClientSecret}, {"URL", &a.URL}}
}

func (a OpenSkyAnnotator) Name() string {
	return reflect.TypeOf(a).Name()
}

func (a OpenSkyAnnotator) Configured() bool {
	return a.Enabled
}

func (a OpenSkyAnnotator) GetDefaultFields() []string {
	return fieldNames(a.Name(), a.samples()...)
}

type openskyFields struct {
	ICAO                          string
	Callsign                      string
	OriginCountry                 string
	Squawk                        string
	OnGround                      bool
	AircraftBarometerAltitudeFeet float64
	GroundSpeedKnots              float64
	TrackDegrees                  float64
}

func (a OpenSkyAnnotator) samples() []any {
	return []any{openskyFields{}, AircraftPosition{}}
}

// openskyToken is the token in use of one API client.
type openskyToken struct {
	lock    sync.Mutex
	value   string
	expires time.Time
	// Not asked for before this, after a failure.
	retry time.Time
}

// drop forgets the token value, which the service refused.
func (t *openskyToken) drop(value string) {
	t.lock.Lock()
	defer t.lock.Unlock()
	if t.value == value {
		t.expires = time.Time{}
	}
}

type openskyKey struct{ id string }

func (a OpenSkyAnnotator) cachedToken(s *store) *openskyToken {
	return keep(s, openskyKey{a.ClientID}, func() *openskyToken { return &openskyToken{} })
}

func (a OpenSkyAnnotator) token(s *store) (value string, err error) {
	t := a.cachedToken(s)
	t.lock.Lock()
	defer t.lock.Unlock()
	if time.Now().Before(t.expires) {
		return t.value, nil
	}
	if time.Now().Before(t.retry) {
		return "", fmt.Errorf("no token: %w", errRateLimited)
	}
	defer func() {
		if err == nil {
			return
		}
		wait := brokenBlock
		var status *statusError
		if errors.As(err, &status) {
			switch {
			case status.code == http.StatusTooManyRequests:
				wait = max(status.retryAfter, brokenBlock)
			case status.code < http.StatusInternalServerError:
				// Wrong credentials do not get better on their own.
				wait = 10 * time.Minute
			}
		}
		t.retry = time.Now().Add(wait)
	}()
	req, err := newRequest(http.MethodPost, openskyTokenURL, strings.NewReader(url.Values{
		"grant_type": {"client_credentials"}, "client_id": {a.ClientID}, "client_secret": {a.ClientSecret},
	}.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	body, _, err := doRequest(req, replyLimit)
	if err != nil {
		return "", fmt.Errorf("getting a token: %w", err)
	}
	var reply struct {
		Token     string `json:"access_token"`
		ExpiresIn int    `json:"expires_in"`
	}
	if err := json.Unmarshal(body, &reply); err != nil || reply.Token == "" {
		return "", errors.New("getting a token: the reply holds none")
	}
	// Renewed a little early.
	t.value, t.expires = reply.Token, time.Now().Add(time.Duration(reply.ExpiresIn)*time.Second-time.Minute)
	return t.value, nil
}

// state asks for the newest state vector of an aircraft. It is nil when
// OpenSky does not see it.
func (a OpenSkyAnnotator) state(s *store, icao string) (state []json.RawMessage, err error) {
	base := a.URL
	if base == "" {
		base = openskyURL
	}
	address, err := serviceURL(base, "states", "all")
	if err != nil {
		return nil, err
	}
	req, err := newRequest("GET", address, nil)
	if err != nil {
		return nil, err
	}
	req.URL.RawQuery = url.Values{"icao24": {strings.ToLower(icao)}}.Encode()
	pace := limiterFor(s, base)
	account := a.ClientSecret != "" && isOpenSky(base)
	perDay := openskyPerDayAnonymous
	if account {
		perDay = openskyPerDayAccount
	}
	var token string
	var noToken bool
	_, err = lookup{
		req: req, lifetime: positionLifetime, nothingLifetime: unseenLifetime,
		// The token first: without it nothing is asked, so nothing may be
		// counted against the day.
		gate: func() (err error) {
			if account {
				if token, err = a.token(s); err != nil {
					noToken = true
					return err
				}
				req.Header.Set("Authorization", "Bearer "+token)
			}
			return pace.wait(openskyInterval, perDay)
		},
		// OpenSky says in a header of its own when to come back.
		header: func(h http.Header) {
			if seconds, err := strconv.Atoi(h.Get(openskyRetryHeader)); err == nil && seconds > 0 {
				pace.block(time.Duration(min(seconds, 86400)) * time.Second)
			}
		},
	}.get(s, func(body []byte) error {
		var reply struct {
			States [][]json.RawMessage `json:"states"`
		}
		if err := json.Unmarshal(body, &reply); err != nil {
			return err
		}
		if len(reply.States) == 0 {
			return errNothing
		}
		state = reply.States[0]
		return nil
	})
	// A failed token request has its own back off.
	if err != nil && !noToken {
		var status *statusError
		if token != "" && errors.As(err, &status) && status.code == http.StatusUnauthorized {
			a.cachedToken(s).drop(token)
		}
		pace.failed(err)
	}
	return state, err
}

func (a OpenSkyAnnotator) Annotate(s *store, m APMessage) (APMessage, error) {
	icao := icaoAddress(GetAPMessageCommonFieldAsString(m, "ICAO"))
	if icao == "" {
		return m, nil
	}
	state, err := a.state(s, icao)
	if state == nil {
		return m, quietRateLimit(a.Name(), err)
	}
	// The vector is a list, each value at its own place. null is unknown.
	text := func(i int) (v string) {
		if i < len(state) {
			_ = json.Unmarshal(state[i], &v)
		}
		return strings.TrimSpace(v)
	}
	number := func(i int) (v float64, ok bool) {
		var p *float64
		if i < len(state) && json.Unmarshal(state[i], &p) == nil && p != nil {
			return *p, true
		}
		return 0, false
	}
	found := openskyFields{ICAO: icao, Callsign: text(1), OriginCountry: text(2), Squawk: text(14)}
	if len(state) > 8 {
		_ = json.Unmarshal(state[8], &found.OnGround)
	}
	added := addFields(APMessage{}, found, a.Name(), nil)
	for _, value := range []struct {
		field string
		index int
		// From metres and metres a second.
		factor float64
	}{
		{"AircraftBarometerAltitudeFeet", 7, 3.28084},
		{"GroundSpeedKnots", 9, 1.943844},
		{"TrackDegrees", 10, 1},
	} {
		key := a.Name() + "." + value.field
		delete(added, key)
		if v, ok := number(value.index); ok {
			added[key] = math.Round(v * value.factor)
		}
	}
	lat, haveLat := number(6)
	lon, haveLon := number(5)
	var positionErr error
	if haveLat && haveLon {
		var position APMessage
		position, positionErr = positionFields(a.Name(), a.ReferenceGeolocation, lat, lon)
		MergeAPMessages(added, position)
		MergeAPMessages(added, mapLinks(a.Name(), "", strings.ToLower(icao), lat, lon))
	}
	selectFields(added, a.SelectedFields)
	return MergeAPMessages(m, added), positionErr
}
