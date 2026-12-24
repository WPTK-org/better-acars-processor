package core_test

import (
	"bytes"
	"compress/zlib"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"math/rand/v2"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/decoder"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
	"github.com/grafana/sobek"
)

// madeUpReports are made-up messages in real formats, by label. The checksummed
// ones take both of the decoder's checksum functions.
func madeUpReports() [][2]string {
	report := "POSN40123W075456,ABCDE,120000,350,FGHIJ,121000,KLMNO,M45,12345"
	return [][2]string{
		{"H1", report + fmt.Sprintf("%04X", core.CRCSDLCReversed(report))},
		{"H1", report + fmt.Sprintf("%04X", core.CRCGenibus(report))},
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
	originals := testutil.ReadFile(t, testutil.Repo("decoder/testdata/crc_original.js"))
	bundle := decoder.Bundle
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
	original, err := core.NewAirframesDecoder(originalBundle(t) + "\n")
	if err != nil {
		t.Fatal(err)
	}
	patched, err := core.NewAirframesDecoder(decoder.Bundle)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range madeUpReports() {
		want, err := original.Call(m[0], m[1])
		if err != nil {
			t.Fatal(err)
		}
		got, err := patched.Call(m[0], m[1])
		if err != nil || got != want {
			t.Errorf("label %s %q: %s %v, unpatched %s", m[0], m[1], got, err, want)
		}
	}

	// The functions themselves, on any text.
	vm := sobek.New()
	helper := "function asciiStringToBytes(data) { const b = new Uint8Array(data.length);" +
		"for (let i = 0; i < data.length; i++) b[i] = data.charCodeAt(i) & 255; return b; }\n"
	if _, err := vm.RunString(helper + testutil.ReadFile(t, testutil.Repo("decoder/testdata/crc_original.js"))); err != nil {
		t.Fatal(err)
	}
	alphabet := []rune("ABC123 ,./-\r\néÿ€\U0001F600")
	random := rand.New(rand.NewPCG(1, 2))
	for name, replacement := range map[string]func(string) int{"crc16IbmSdlcRev": core.CRCSDLCReversed, "crc16Genibus": core.CRCGenibus} {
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
	d, err := core.NewAirframesDecoder(decoder.Bundle)
	if err != nil {
		t.Fatal(err)
	}
	for _, check := range []string{
		"Date.prototype.getHours === Date.prototype.getUTCHours",
		"Date.prototype.getDate === Date.prototype.getUTCDate",
		"new Date(0).getTimezoneOffset() === 0",
		"new Date(3600000).toTimeString() === '01:00:00 GMT+0000'",
	} {
		if v, err := d.Vm.RunString(check); err != nil || !v.ToBoolean() {
			t.Errorf("%s: %v %v", check, v, err)
		}
	}
	// A date made from parts is local time, which the above does not cover.
	if found := regexp.MustCompile(`new Date\([^()]*,`).FindString(decoder.Bundle); found != "" {
		t.Errorf("the decoder makes a local date: %s", found)
	}
}

func TestDecoderLimits(t *testing.T) {
	d, err := core.NewAirframesDecoder(decoder.Bundle + `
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
		if _, err := d.Call(label, ""); err == nil {
			t.Errorf("%s was not stopped", label)
		}
	}
	// The expression gives up, which reads as no match.
	if got, err := d.Call("regex", ""); got != "false" && err == nil {
		t.Errorf("regex: %q", got)
	}
	if _, err := d.Call("H1", strings.Repeat("A", core.DecodeMaxInput)); err == nil {
		t.Error("a very long message was decoded")
	}
	if got, err := d.Call("H1", "text"); got != "ok" || err != nil {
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
	if _, err := core.Airframes(); err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := range b.N {
		m := messages[i%len(messages)]
		core.Translate(m[0], m[1], "", "")
	}
}

// ohmaMessage is a made-up OHMA downlink: compressed JSON in base64.
func ohmaMessage(t *testing.T, content string) string {
	t.Helper()
	var compressed bytes.Buffer
	w := zlib.NewWriter(&compressed)
	if _, err := w.Write([]byte(content)); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return "OHMA" + base64.StdEncoding.EncodeToString(compressed.Bytes())
}

// A short message cannot make the decoder take much memory, which the time
// limit does not stop.
func TestDecoderBoundsExpansion(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	if _, err := core.Airframes(); err != nil {
		t.Fatal(err)
	}
	const deep = 30000
	for name, content := range map[string]string{
		"nesting that indenting makes gigabytes": `{"message":"` + strings.Repeat("[", deep) + strings.Repeat("]", deep) + `"}`,
		"inflates to megabytes":                  `{"message":"` + strings.Repeat("A", 2<<20) + `"}`,
		"nested megabytes deep":                  strings.Repeat("[", 2<<20),
	} {
		text := ohmaMessage(t, content)
		if len(text) > core.DecodeMaxInput-2 {
			t.Fatalf("%s: %d bytes would not be decoded", name, len(text))
		}
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		start := time.Now()
		d := core.Translate("H1", text, core.FromAircraft, "")
		took := time.Since(start)
		runtime.ReadMemStats(&after)
		if mb := (after.TotalAlloc - before.TotalAlloc) >> 20; mb > 100 || took > 2*time.Second {
			t.Errorf("%s: %d MB and %v", name, mb, took)
		}
		if len(d.Text) > 1<<17 {
			t.Errorf("%s: %d bytes of translation", name, len(d.Text))
		}
	}
	// A real one still reads.
	if d := core.Translate("H1", ohmaMessage(t, `{"message":"{\"note\":\"MADE UP\"}"}`), core.FromAircraft, ""); d.Translation != core.TranslationDone || !strings.Contains(d.Text, `{"note":"MADE UP"}`) {
		t.Errorf("%+v", d)
	}
}

// The bounds hold for every plugin: they are on the functions plugins use.
func TestDecoderJSONBounds(t *testing.T) {
	d, err := core.NewAirframesDecoder(decoder.Bundle)
	if err != nil {
		t.Fatal(err)
	}
	for script, ok := range map[string]bool{
		`JSON.parse('{"a":[1,"}[{",{"b\\"":2}]}')`:                  true,
		`JSON.parse('['.repeat(32) + ']'.repeat(32))`:               true,
		`JSON.parse('['.repeat(33) + ']'.repeat(33))`:               false,
		`JSON.parse('{"' + 'k'.repeat(129) + '":1}')`:               false,
		`JSON.parse('{"k":"' + 'v'.repeat(1000) + '"}')`:            true,
		`if (JSON.stringify({a:[1]}, null, 2) !== '{"a":[1]}') x()`: true,
	} {
		if _, err := d.Vm.RunString(script); (err == nil) != ok {
			t.Errorf("%s: %v", script, err)
		}
	}
}

// bundle.js is generated, and build.mjs records what it wrote. This catches an
// edit by hand, not one that also changes the record: that takes running
// build.mjs again, which the tests cannot, having no Node.
func TestBundleUnchanged(t *testing.T) {
	sum := sha256.Sum256([]byte(decoder.Bundle))
	if want := strings.TrimSpace(testutil.ReadFile(t, testutil.Repo("decoder/bundle.sha256"))); hex.EncodeToString(sum[:]) != want {
		t.Errorf("decoder/bundle.js is not what build.mjs wrote (%x, want %s): change build.mjs and run it", sum, want)
	}
}

// The time limit of a call that panicked must not stop a later one.
func TestADecodeThatPanicsEndsItsTimeLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		decoder, err := core.NewAirframesDecoder(`function decodeMessage(label, text) { if (text == "FAULT") fault(); return text }`)
		if err != nil {
			t.Fatal(err)
		}
		if err := decoder.Vm.Set("fault", func() { panic("made-up fault") }); err != nil {
			t.Fatal(err)
		}
		func() {
			defer func() {
				if recover() == nil {
					t.Error("no panic")
				}
			}()
			_, _ = decoder.Call("H1", "FAULT")
		}()
		time.Sleep(time.Minute)
		if got, err := decoder.Call("H1", "GOOD"); err != nil || got != "GOOD" {
			t.Errorf("the next call gave %q, %v", got, err)
		}
	})
}
