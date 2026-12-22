package main

import (
	"strings"
	"testing"
)

// sentText is the text a public webhook is sent for m after redaction.
func sentText(t *testing.T, m *ACARSMessage, redact RedactStep, before ...ProcessingStep) string {
	t.Helper()
	network := newFakeServer(t)
	steps := append(before, ProcessingStep{Redact: redact, Send: ReceiverStep{Webhook: WebHookReceiver{
		PublicPosting: PublicPosting{Public: true}, URL: network.URL, Method: "POST",
		PayloadGoTemplate: `{{ index . "ACARSProcessor.MessageText" }}`,
	}}})
	s := newStore()
	defer s.close()
	newPipeline(steps, s).process(APMessageQeueueItem{Message: m, APMessage: m.Prepare()})
	return onlyRequest(t, network).Body
}

func assertHidden(t *testing.T, text, sent string, secrets ...string) {
	t.Helper()
	for _, secret := range secrets {
		if strings.Contains(strings.ToUpper(sent), strings.ToUpper(secret)) {
			t.Errorf("%q: %q was sent: %q", text, secret, sent)
		}
	}
}

// Every mask looks at the text as received, so that one cannot hide part of
// what another would have recognised.
func TestMasksDoNotBreakEachOther(t *testing.T) {
	useConfig(t, Config{})
	for text, secrets := range map[string][]string{
		"AT N40.123 W073.456 OK":               {"40.", "073", "456"},
		"MAIL JO.XY123@EXAMPLE.COM OK":         {"JO.", "EXAMPLE"},
		"CALL 555-123-4567 OR +1 212 555 0123": {"555", "4567", "0123"},
	} {
		sent := sentText(t, &ACARSMessage{FlightNumber: "XY123", MessageText: text}, RedactStep{Enabled: true})
		assertHidden(t, text, sent, secrets...)
	}
}

func TestOwnFlightNumberIsHidden(t *testing.T) {
	useConfig(t, Config{})
	for _, c := range []struct {
		flight, text string
		secrets      []string
	}{
		{"UA1234", "SEE FLT1234 NOW", []string{"1234"}},
		{"UA1234", "SEE FLE1234 NOW", []string{"1234"}},
		{"UA1234", "REF AB1234CD AND X001234Y", []string{"1234"}},
		{"UA0023", "THIS IS UAL 23 HERE", []string{"23"}},
		{"UA5", "THIS IS UAL5 HERE", []string{"UAL5"}},
		{"UAL0023", "THIS IS UA 23 HERE", []string{"23"}},
		{"BAW12K", "THIS IS BAW 12K HERE", []string{"12K"}},
		{"EZY38HK", "THIS IS EZY38HK HERE", []string{"38HK"}},
		{"", "BEHIND BAW12K AND EZY38HK", []string{"BAW12K", "EZY38HK"}},
	} {
		sent := sentText(t, &ACARSMessage{FlightNumber: c.flight, MessageText: c.text}, RedactStep{Enabled: true})
		assertHidden(t, c.text, sent, c.secrets...)
	}
	// Flight levels are still readable.
	if sent := sentText(t, &ACARSMessage{FlightNumber: "UA1234", MessageText: "CLIMB FL350 AND FL90"}, RedactStep{Enabled: true}); sent != "CLIMB FL350 AND FL90" {
		t.Errorf("flight levels: %q", sent)
	}
}

func TestTitledNamesAreHidden(t *testing.T) {
	useConfig(t, Config{})
	for _, text := range []string{
		"CAPT J SMITH OK", "CAPT J. SMITH OK", "MR J SMITH OK", "CAPT JOHN Q SMITH OK",
		"CAPT/JONES OK", "CAPT-JONES OK", "CAPT\nJONES OK", "FO:\r\nJ JONES OK",
	} {
		assertHidden(t, text, sentText(t, &ACARSMessage{MessageText: text}, RedactStep{Enabled: true}), "SMITH", "JONES", "JOHN")
	}
}

func TestMoreRegistrationsAreHidden(t *testing.T) {
	useConfig(t, Config{})
	for _, reg := range []string{"A6-EDA", "T7-ABC", "P4-XYZ", "B-1234", "B-LAB", "HK-4321", "RA-12345", "CFABC", "CGXYZ"} {
		text := "BEHIND " + reg + " NOW"
		assertHidden(t, text, sentText(t, &ACARSMessage{MessageText: text}, RedactStep{Enabled: true}), reg)
	}
}

func TestMorePositionsAreHidden(t *testing.T) {
	useConfig(t, Config{})
	for text, secrets := range map[string][]string{
		"AT 40.71N 74.01W OK":  {"40", "74", ".01"},
		"AT 4030.5N/07345.2W":  {"4030", "7345", ".2"},
		"AT 40N074W OK":        {"40N", "074"},
		"LAT N35 21.5 OK":      {"35", "21"},
		"LAT 35 21.5N LON 80W": {"35", "21", "80"},
	} {
		assertHidden(t, text, sentText(t, &ACARSMessage{MessageText: text}, RedactStep{Enabled: true}), secrets...)
	}
}

// A flight number or callsign an annotator found is the aircraft's too.
func TestOwnCallsignFromAnAnnotatorIsHidden(t *testing.T) {
	useConfig(t, Config{})
	for _, field := range []string{"Tar1090Annotator.Callsign", "ADSBdbAnnotator.Route.CallsignIATA", "ADSBExchangeAnnotator.Aircraft.[0].FlightNumber"} {
		m := APMessage{field: "QQ7 ", ACARSProcessorPrefix + "MessageText": "AS QQ 7 NOW"}
		got := (RedactStep{Enabled: true}).apply(m)
		assertHidden(t, field, got[ACARSProcessorPrefix+"MessageText"].(string), "QQ 7")
	}
}

// Hiding one thing can bare the edge of another that was glued to it.
func TestWhatWasGluedToAMaskIsHiddenToo(t *testing.T) {
	useConfig(t, Config{})
	text := "PNU 0805070122DL1379 AND N123AB0805070DL1380"
	assertHidden(t, text, sentText(t, &ACARSMessage{MessageText: text}, RedactStep{Enabled: true}), "1379", "1380", "N123AB")
}

// Ordinary words and random data are left alone.
func TestMasksLeaveOrdinaryTextAlone(t *testing.T) {
	useConfig(t, Config{})
	for _, text := range []string{
		"TELL THE FA, REPORTS POWER", "TO FIND 6 PAX\nWAITING", "CODE QQQ3V HERE",
	} {
		if sent := sentText(t, &ACARSMessage{MessageText: text}, RedactStep{Enabled: true}); sent != text {
			t.Errorf("%q: %q", text, sent)
		}
	}
}

// The number is also hidden alone when it ends in letters.
func TestOwnSuffixedNumberIsHidden(t *testing.T) {
	useConfig(t, Config{})
	for _, c := range []struct{ flight, text, secret string }{
		{"EZY38HK", "CALLSIGN 38HK CHECK IN", "38HK"},
		{"EZY38HK", "CALLSIGN 038hk CHECK IN", "38hk"},
		{"BAW123A", "AS 123A NOW", "123A"},
		{"BAW123", "AS 123A NOW", "123"},
	} {
		sent := sentText(t, &ACARSMessage{FlightNumber: c.flight, MessageText: c.text}, RedactStep{Enabled: true})
		assertHidden(t, c.text, sent, c.secret)
	}
}

// A title is found even where another title's name took its place.
func TestTitleAfterTitleIsHidden(t *testing.T) {
	useConfig(t, Config{})
	for _, text := range []string{
		"TELL THE FA\nPLEASE CAPT SMITH", "SFO/CA-THEN CAPT SMITH", "CAPT DR SMITH OK", "PAX NAME MR. SMITH",
		"FA AND MR CAPT J SMITH",
	} {
		assertHidden(t, text, sentText(t, &ACARSMessage{MessageText: text}, RedactStep{Enabled: true}), "SMITH")
	}
}

// A flight number broken over two lines is still the flight's.
func TestOwnIdentifiersAcrossLinesAreHidden(t *testing.T) {
	useConfig(t, Config{})
	for _, c := range []struct{ tail, flight, text, secret string }{
		{"", "UA23", "RETURNING AS UA\n23", "23"},
		{"", "UA23", "RETURNING AS UA\t23", "23"},
		{"", "UA23", "RETURNING AS UA\r\n023 NOW", "023"},
		{"N12AB", "", "THIS IS N12\r\nAB HERE", "N12"},
		{"N12AB", "", "THIS IS N\t12AB HERE", "12AB"},
		{"", "UA23", "RETURNING AS UA \r\n23", "23"},
		{"", "UA23", "RETURNING AS UA\n 23", "23"},
		{"N12AB", "", "THIS IS N12 \r\nAB HERE", "N12"},
	} {
		sent := sentText(t, &ACARSMessage{AircraftTailCode: c.tail, FlightNumber: c.flight, MessageText: c.text}, RedactStep{Enabled: true})
		assertHidden(t, c.text, sent, c.secret)
	}
}
