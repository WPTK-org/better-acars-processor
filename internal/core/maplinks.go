package core

import (
	"fmt"
	"net/url"
	"strings"
	"unicode"
)

// MapLinks are links to maps showing an aircraft an annotator found.
type MapLinks struct {
	Tar1090Link      string `ap:"Tar1090Link"`
	ADSBExchangeLink string `ap:"ADSBExchangeLink"`
	OSMLink          string `ap:"OSMLink"`
	GoogleMapsLink   string `ap:"GoogleMapsLink"`
}

// MakeMapLinks makes the link fields an annotator has something for. publicURL is
// the address of a tar1090 that readers of a message can open; the address the
// program uses is never linked, as it may name hosts on a private network.
func MakeMapLinks(annotator, publicURL, hex string, lat, lon float64) APMessage {
	var links MapLinks
	if hex = strings.ToLower(ICAOAddress(hex)); hex != "" {
		links.ADSBExchangeLink = "https://globe.adsbexchange.com/?icao=" + hex
		if u, err := url.Parse(publicURL); err == nil && publicURL != "" {
			if !strings.HasSuffix(u.Path, "/") {
				u = u.JoinPath("/")
			}
			// Added to what is there, as it is written.
			if u.RawQuery != "" {
				u.RawQuery += "&"
			}
			u.RawQuery += "icao=" + hex + "&zoom=9"
			links.Tar1090Link = u.String()
		}
	}
	if lat != 0 || lon != 0 {
		links.OSMLink = fmt.Sprintf("https://www.openstreetmap.org/?mlat=%f&mlon=%f#map=10/%f/%f", lat, lon, lat, lon)
		links.GoogleMapsLink = fmt.Sprintf("https://www.google.com/maps/search/?api=1&query=%f%%2C%f", lat, lon)
	}
	fields := FormatAsAPMessage(links, annotator)
	for key, value := range fields {
		if value == "" {
			delete(fields, key)
		}
	}
	return fields
}

// WebLink is a link an outside service sent, or "" for one that is not a web
// address or holds a character that would break JSON or the link. Receiver
// templates may put a link into JSON without json.
func WebLink(s string) string {
	breaks := func(r rune) bool { return r == '"' || r == '\\' || unicode.IsSpace(r) || unicode.IsControl(r) }
	if !IsWebAddress(s) || strings.ContainsFunc(s, breaks) {
		return ""
	}
	return s
}

func IsWebAddress(s string) bool {
	u, err := url.Parse(s)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}
