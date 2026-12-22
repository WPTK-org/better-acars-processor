package main

import (
	"fmt"
	"math/rand/v2"
	"regexp"
	"strings"
	"testing"

	"github.com/grafana/sobek"
)

// madeUpReports are made-up messages in real formats, by label. The checksummed
// ones take both of the decoder's checksum functions.
func madeUpReports() [][2]string {
	report := "POSN40123W075456,ABCDE,120000,350,FGHIJ,121000,KLMNO,M45,12345"
	return [][2]string{
		{"H1", report + fmt.Sprintf("%04X", crcSDLCReversed(report))},
		{"H1", report + fmt.Sprintf("%04X", crcGenibus(report))},
		{"H1", report + "0000"},
		{"80", "3N01 POSRPT 0001/01 KAAA/KBBB .N999ZZ\r\n/POS N40123W075456/ALT +35000/FOB 123/UTC 1200"},
		{"83", "001PR01123456N4012.3W07545.6,35000"},
		{"QQ", "KAAAKBBB1200"},
		{"5Z", "made up text"},
		{"Q0", ""},
	}
}

// originalBundle is the bundle with the decoder's own checksum functions.
func originalBundle(t *testing.T) string {
	t.Helper()
	originals := readFile(t, "decoder/testdata/crc_original.js")
	bundle := decoderBundle
	for stub, original := range map[string]string{
		"function crc16IbmSdlcRev(data) { return hostCrcSdlcRev(data); }": "function crc16IbmSdlcRev(data)",
		"function crc16Genibus(data) { return hostCrcGenibus(data); }":    "function crc16Genibus(data)",
	} {
		_, body, ok := strings.Cut(originals, original)
		body, _, _ = strings.Cut(body, "\nfunction ")
		if !ok || !strings.Contains(bundle, stub) {
			t.Fatalf("%s is not replaced: run decoder/build.mjs", original)
		}
		bundle = strings.Replace(bundle, stub, original+body, 1)
	}
	return bundle
}

// The Go checksums answer as the ones they replaced, on their own and through
// the decoder.
func TestCRCReplacement(t *testing.T) {
	original, err := newAirframesDecoder(originalBundle(t) + "\n")
	if err != nil {
		t.Fatal(err)
	}
	patched, err := newAirframesDecoder(decoderBundle)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range madeUpReports() {
		want, err := original.call(m[0], m[1])
		if err != nil {
			t.Fatal(err)
		}
		got, err := patched.call(m[0], m[1])
		if err != nil || got != want {
			t.Errorf("label %s %q: %s %v, unpatched %s", m[0], m[1], got, err, want)
		}
	}

	// The functions themselves, on any text.
	vm := sobek.New()
	helper := "function asciiStringToBytes(data) { const b = new Uint8Array(data.length);" +
		"for (let i = 0; i < data.length; i++) b[i] = data.charCodeAt(i) & 255; return b; }\n"
	if _, err := vm.RunString(helper + readFile(t, "decoder/testdata/crc_original.js")); err != nil {
		t.Fatal(err)
	}
	alphabet := []rune("ABC123 ,./-\r\néÿ€\U0001F600")
	random := rand.New(rand.NewPCG(1, 2))
	for name, replacement := range map[string]func(string) int{"crc16IbmSdlcRev": crcSDLCReversed, "crc16Genibus": crcGenibus} {
		function, ok := sobek.AssertFunction(vm.Get(name))
		if !ok {
			t.Fatal(name, "is missing")
		}
		for range 500 {
			data := make([]rune, random.IntN(80))
			for i := range data {
				data[i] = alphabet[random.IntN(len(alphabet))]
			}
			want, err := function(sobek.Undefined(), vm.ToValue(string(data)))
			if err != nil {
				t.Fatal(err)
			}
			if got := replacement(string(data)); int64(got) != want.ToInteger() {
				t.Fatalf("%s(%q) = %d, want %d", name, string(data), got, want.ToInteger())
			}
		}
	}
}

// The host's time zone never changes what the decoder says.
func TestDecoderUsesUTC(t *testing.T) {
	d, err := newAirframesDecoder(decoderBundle)
	if err != nil {
		t.Fatal(err)
	}
	for _, check := range []string{
		"Date.prototype.getHours === Date.prototype.getUTCHours",
		"Date.prototype.getDate === Date.prototype.getUTCDate",
		"new Date(0).getTimezoneOffset() === 0",
		"new Date(3600000).toTimeString() === '01:00:00 GMT+0000'",
	} {
		if v, err := d.vm.RunString(check); err != nil || !v.ToBoolean() {
			t.Errorf("%s: %v %v", check, v, err)
		}
	}
	// A date made from parts is local time, which the above does not cover.
	if found := regexp.MustCompile(`new Date\([^()]*,`).FindString(decoderBundle); found != "" {
		t.Errorf("the decoder makes a local date: %s", found)
	}
}

func TestDecoderLimits(t *testing.T) {
	d, err := newAirframesDecoder(decoderBundle + `
var decodeMessage = (label, text) => {
	if (label === 'loop') { for (;;) { try { while (true) {} } catch (e) {} } }
	if (label === 'deep') { const f = () => f(); f(); }
	if (label === 'regex') { return String(/^(?=a)(a+)+$/.test('a'.repeat(40) + '!')); }
	return 'ok';
};`)
	if err != nil {
		t.Fatal(err)
	}
	for _, label := range []string{"loop", "deep"} {
		if _, err := d.call(label, ""); err == nil {
			t.Errorf("%s was not stopped", label)
		}
	}
	// The expression gives up, which reads as no match.
	if got, err := d.call("regex", ""); got != "false" && err == nil {
		t.Errorf("regex: %q", got)
	}
	if _, err := d.call("H1", strings.Repeat("A", decodeMaxInput)); err == nil {
		t.Error("a very long message was decoded")
	}
	if got, err := d.call("H1", "text"); got != "ok" || err != nil {
		t.Errorf("after all that: %q %v", got, err)
	}
}

// docs/decode-benchmark.md says how to run this on another computer.
func BenchmarkTranslate(b *testing.B) {
	messages := append(madeUpReports(),
		[2]string{"18", "010203,N999ZZ/XX0001,N3130.00 W08115.00,112246,16041,370,271132"},
		[2]string{"19", "POS ABCDE /1819/13597/FL360/273051"},
		[2]string{"39", "010239 KAAA KBBB7\r\n/FN 0001\r\n2250 \r\n/TCI "},
		[2]string{"81", "SMOOTH RIDE UP HERE"})
	if _, err := airframes(); err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := range b.N {
		m := messages[i%len(messages)]
		translate(m[0], m[1], "", "")
	}
}
