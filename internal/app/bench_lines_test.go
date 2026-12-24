package app_test

import (
	"fmt"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/annotators"
	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/filters"
	"github.com/WPTK-org/better-acars-processor/v3/internal/receivers"
)

// benchTexts are made-up texts in the forms that are most common on the air, by
// label: engine and position reports, a few free texts and one that no decoder
// knows.
var benchTexts = [][2]string{
	{"H1", `POSN40123W075456,ABCDE,120000,350,FGHIJ,121000,KLMNO,M45,12345`},
	{"H1", `FPN/RI:DA:KAAA:AA:KBBB:CR:KAAAKBBB01:A:MADEUP1.UL1:F:ABCDE..FGHIJ..KLMNO`},
	{"80", `3N01 POSRPT 0001/01 KAAA/KBBB .N999ZZ\r\n/POS N40123W075456/ALT +35000/FOB 123/UTC 1200`},
	{"SA", `0EV120000V/`},
	{"Q0", ``},
	{"5Z", `MADE UP FREE TEXT PLEASE SEND THE LATEST WEATHER FOR ARRIVAL`},
	{"B9", `/AAAAAA0.TI2/024KAAAA1234`},
	{"16", `120000,35000,0450, 123,N 40.123 W 75.456`},
}

// benchACARS is line number i as acarsdec sends it.
func benchACARS(i int) []byte {
	m := benchTexts[i%len(benchTexts)]
	return fmt.Appendf(nil, `{"timestamp":%d.25,"station_id":"TEST-STATION","channel":1,"freq":131.55,"level":-12.5,"error":0,"mode":"2","label":"%s","block_id":"3","ack":false,"tail":"N%05d","flight":"XX%04d","msgno":"M%02dA","text":"%s","assstat":"skipped","app":{"name":"acarsdec","ver":"4.0"}}`,
		1760000000+i, m[0], i%99999, i%9999, i%99, m[1])
}

// benchVDLM2 is line number i as dumpvdl2 sends it.
func benchVDLM2(i int) []byte {
	m := benchTexts[i%len(benchTexts)]
	return fmt.Appendf(nil, `{"vdl2":{"app":{"name":"dumpvdl2","ver":"2.4.0"},"avlc":{"cr":"Command","src":{"addr":"%06X","type":"Aircraft","status":"Airborne"},"dst":{"addr":"DEF002","type":"Ground station"},"frame_type":"I","rseq":1,"sseq":2,"poll":false,"acars":{"err":false,"crc_ok":true,"more":false,"reg":".N%05d","mode":"2","label":"%s","blk_id":"4","ack":"!","flight":"XX%04d","msg_num":"S%02d","msg_num_seq":"A","msg_text":"%s"}},"burst_len_octets":140,"freq":136975000,"idx":0,"freq_skew":1.25,"hdr_bits_fixed":0,"noise_level":-48.5,"octets_corrected_by_fec":1,"sig_level":-21.5,"station":"TEST-STATION","t":{"sec":%d,"usec":250000}}}`,
		0xA00000+i, i%99999, m[0], i%9999, i%99, m[1], 1760000000+i)
}

// benchLine is one line of a stream that is five parts VDLM2 to one part ACARS,
// as a busy receiver hears it.
func benchLine(i int) []byte {
	if i%6 == 0 {
		return benchACARS(i / 6)
	}
	return benchVDLM2(i)
}

// benchSteps are the steps of the example config with a duplicate window, and a
// webhook in place of Discord.
func benchSteps(url string) []config.ProcessingStep {
	f := filters.FilterStep{Builtin: filters.BuiltinFilter{HasText: new(true), DuplicateWindowSeconds: 60}}
	f.InitMemory()
	return []config.ProcessingStep{
		{Filter: f, Annotate: annotators.AnnotateStep{Label: annotators.LabelAnnotator{Enabled: true}}},
		{Send: receivers.ReceiverStep{Webhook: receivers.WebHookReceiver{URL: url, PayloadGoTemplate: `{"text":"{{ index . "ACARSProcessor.MessageText" }}"}`}}},
	}
}

func benchDecode(b testing.TB, line []byte) core.Message {
	b.Helper()
	m, err := app.DecodeLine(line)
	if err != nil {
		b.Fatalf("%v: %s", err, line)
	}
	return m
}
