package core_test

import (
	"context"
	"errors"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/annotators"
	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/receivers"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

// Every client that calls out must obey BlockPrivateAddresses: a receiver or a
// lookup that skips the guarded dialer would let a config reach a private
// address that the setting says is closed. Two tests hold this: one calls each
// kind of client with the setting on, and one lists every place in the program
// that makes a connection, so that a new one cannot be added without a decision.

// useBlock turns BlockPrivateAddresses on, with allowed hosts listed.
func useBlock(t *testing.T, allowed ...string) {
	t.Helper()
	testutil.UseConfig(t, config.Config{ACARSProcessorSettings: core.ACARSProcessorSettings{
		BlockPrivateAddresses: true, AllowedPrivateAddresses: allowed,
	}})
	core.HTTPClient.CloseIdleConnections()
	core.BaseTransport().(testutil.GuardTransport).Loopback.(*http.Transport).CloseIdleConnections()
}

func refused(err error) bool {
	return errors.Is(err, core.ErrBlockedAddress) || err != nil && strings.Contains(err.Error(), core.ErrBlockedAddress.Error())
}

// a listener on loopback that accepts and ignores connections
func loopbackListener(t *testing.T) net.Listener {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			_ = c.Close()
		}
	}()
	t.Cleanup(func() { _ = l.Close() })
	return l
}

func TestOutboundClientsGuarded(t *testing.T) {
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("{}")) }))
	defer web.Close()
	tcp := loopbackListener(t)
	udp, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = udp.Close() }()

	// Each client makes one call to a loopback address, and says what came of it.
	clients := map[string]func(t *testing.T) error{
		"HTTP request": func(*testing.T) error {
			req, err := core.NewRequest(http.MethodGet, web.URL, nil)
			if err != nil {
				return err
			}
			_, _, err = core.DoRequest(req, core.ReplyLimit)
			return err
		},
		"watchlist and dataset refresh": func(t *testing.T) error {
			return annotators.FetchDataset(web.URL, filepath.Join(t.TempDir(), "list.json"), 1<<20, func([]byte) error { return nil })
		},
		"Forward over TCP": func(t *testing.T) error {
			state := core.NewStore()
			t.Cleanup(state.Close)
			_, err := receivers.ForwardReceiver{Address: tcp.Addr().String(), Protocol: "tcp"}.Send(state, core.Delivery{Message: testutil.ReceivedMessage(), Raw: []byte("{}")})
			return err
		},
		"Forward over UDP": func(t *testing.T) error {
			state := core.NewStore()
			t.Cleanup(state.Close)
			_, err := receivers.ForwardReceiver{Address: udp.LocalAddr().String(), Protocol: "udp"}.Send(state, core.Delivery{Message: testutil.ReceivedMessage(), Raw: []byte("{}")})
			return err
		},
		"MQTT over TCP": func(t *testing.T) error { return sendMQTT(t, "mqtt://"+tcp.Addr().String()) },
		"MQTT over a websocket": func(t *testing.T) error {
			return sendMQTT(t, "ws://"+tcp.Addr().String()+"/mqtt")
		},
		// The tls variants reach the same dialer, and the listener answers no
		// handshake: the call fails after the address is let through, and that is
		// not a refusal.
		"MQTT over TLS": func(t *testing.T) error { return sendMQTT(t, "mqtts://"+tcp.Addr().String()) },
		"MQTT over a secure websocket": func(t *testing.T) error {
			return sendMQTT(t, "wss://"+tcp.Addr().String()+"/mqtt")
		},
	}
	for name, call := range clients {
		t.Run(name, func(t *testing.T) {
			useBlock(t)
			if err := call(t); !refused(err) {
				t.Errorf("with BlockPrivateAddresses on, the call was not refused: %v", err)
			}
			// The address is listed, so the guard is the only reason for the refusal.
			useBlock(t, "127.0.0.1")
			if err := call(t); refused(err) {
				t.Errorf("a listed address was refused: %v", err)
			}
		})
	}
}

// sendMQTT sends one message to a broker that is not there, and returns why it failed.
func sendMQTT(t *testing.T, broker string) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	t.Cleanup(core.SetShutdown(ctx))
	state := core.NewStore()
	// Closed here, not at the end of the test: the client keeps retrying and
	// logging, which reads the settings the next call of the test replaces.
	defer state.Close()
	return testutil.Send(receivers.MQTTReceiver{Broker: broker, TopicPrefix: "guard"}, state, testutil.ReceivedMessage())
}

// connectionSites is every place in the program's own code that opens a
// connection or makes an HTTP client, counted by what it does. A change to this
// list is a decision about BlockPrivateAddresses, which is why it is a list.
var connectionSites = map[string]struct {
	count int
	// guard is what the file uses to apply the rules, empty for a site that is
	// left out on purpose, with why. "-" is a site that only names a client
	// whose dialer is made elsewhere in the list.
	guard string
	why   string
}{
	"internal/core/httpclient.go|http.Client{":             {1, "-", "HTTPClient: the transport it is given is the default one, which dials through guardedDial (the rows below)"},
	"internal/core/httpclient.go|http.DefaultTransport":    {1, "guardedDial", "its DialContext is guardedDial"},
	"internal/core/httpclient.go|net.Dialer{":              {1, "guardedDial", "the dialer that guardedDial wraps"},
	"internal/core/retry.go|http.DefaultTransport":         {1, "-", "the transport of HTTPClient, as above"},
	"internal/core/llm.go|http.Client{":                    {2, "currentDialRules", "the language model client checks the address it connects to"},
	"internal/core/llm.go|http.Transport{":                 {1, "currentDialRules", "as above"},
	"internal/core/llm.go|net.Dialer{":                     {1, "currentDialRules", "as above"},
	"internal/core/llm.go|.DialContext(":                   {1, "currentDialRules", "as above"},
	"internal/core/llm_azure.go|http.Client{":              {1, "guardedDial", "the Entra ID token client dials through guardedDial, except a managed identity endpoint, which is reached directly on purpose"},
	"internal/core/llm_azure.go|http.Transport{":           {1, "guardedDial", "as above"},
	"internal/core/llm_azure.go|net.Dialer{":               {1, "guardedDial", "as above"},
	"internal/core/llm_azure.go|.DialContext(":             {1, "guardedDial", "as above: the direct dial of a link-local sign-in endpoint is limited to local addresses"},
	"internal/core/llm_bedrock.go|http.Client{":            {1, "-", "a copy of the language model client's guarded transport"},
	"internal/core/llm_bedrock.go|net.Dialer{":             {1, "-", "reaches only AWS's fixed metadata addresses, for an instance's role"},
	"internal/core/llm_bedrock.go|.DialContext(":           {1, "-", "as above"},
	"internal/core/guard.go|.DialContext(":                 {1, "GuardedDialer", "the guard itself: a dialer with the Control that checks the address"},
	"internal/core/settings.go|net.Dialer{":                {1, "-", "Dialer, the base of the guarded dialers"},
	"internal/receivers/receiver_forward.go|.DialContext(": {1, "core.DialContext", "Forward"},
	"internal/receivers/receiver_mqtt.go|.DialContext(":    {2, "core.GuardedDialer", "mqtt.DialContext with a guarded dialer, and the websocket dial"},
	"internal/app/source_acarshub.go|.DialContext(":        {1, "", "a source: it connects to the person's own decoder or hub, which is usually on the same network, and BlockPrivateAddresses is about what the program sends out"},
	"internal/app/healthcheck.go|http.Client{":             {1, "", "-healthcheck asks this program's own server on loopback"},
	"internal/app/healthcheck.go|http.Transport{":          {1, "", "as above"},
}

var connectionPatterns = []*regexp.Regexp{
	regexp.MustCompile(`http\.Client\{`), regexp.MustCompile(`http\.Transport\{`), regexp.MustCompile(`net\.Dialer\{`),
	regexp.MustCompile(`\.DialContext\(`), regexp.MustCompile(`http\.DefaultClient`), regexp.MustCompile(`http\.DefaultTransport`),
	regexp.MustCompile(`tls\.Dial`), regexp.MustCompile(`net\.Dial\(`),
	// DialTimeout, DialUDP, DialTCP, DialIP, DialUnix and the Dial of a net.Dialer that was declared as a variable.
	regexp.MustCompile(`net\.Dial[A-Z]\w*\(`), regexp.MustCompile(`\.Dial\(`),
	regexp.MustCompile(`http\.(Get|Post|Head|PostForm)\(`), regexp.MustCompile(`websocket\.Dial`),
}

// declarationAt is the text of the top-level declaration that holds lines[i]:
// from the last line before it that starts in the first column with a keyword
// to the first line from it that closes in the first column.
func declarationAt(lines []string, i int) string {
	opens := func(line string) bool {
		return strings.HasPrefix(line, "func ") || strings.HasPrefix(line, "var ") || strings.HasPrefix(line, "type ") || strings.HasPrefix(line, "const ")
	}
	closes := func(line string) bool { return strings.HasPrefix(line, "}") || strings.HasPrefix(line, ")") }
	start := i
	for start > 0 && !opens(lines[start]) {
		start--
	}
	end := i
	for end < len(lines)-1 && !closes(lines[end]) {
		end++
	}
	return strings.Join(lines[start:end+1], "\n")
}

func TestEveryConnectionSiteIsDecided(t *testing.T) {
	found := map[string]int{}
	err := filepath.WalkDir("..", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		slash := filepath.ToSlash(path)
		if d.IsDir() && (d.Name() == "testutil" || d.Name() == "testdata") || !strings.HasSuffix(slash, ".go") || strings.HasSuffix(slash, "_test.go") {
			if d.IsDir() && (d.Name() == "testutil" || d.Name() == "testdata") {
				return filepath.SkipDir
			}
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		lines := strings.Split(string(data), "\n")
		for i, line := range lines {
			if trimmed := strings.TrimSpace(line); strings.HasPrefix(trimmed, "//") {
				continue
			}
			for _, pattern := range connectionPatterns {
				if n := len(pattern.FindAllString(line, -1)); n > 0 {
					site := "internal/" + strings.TrimPrefix(slash, "../") + "|" + strings.ReplaceAll(pattern.String(), `\`, "")
					found[site] += n
					// The guard is named in the declaration that holds the site, not
					// anywhere in the file: an unguarded dial in a file that has a guarded
					// one somewhere else must not pass.
					if want, ok := connectionSites[site]; ok && want.guard != "" && want.guard != "-" && !strings.Contains(line, "*http.Client{") && !strings.Contains(declarationAt(lines, i), want.guard) {
						t.Errorf("%s:%d: the declaration around it does not name %s: %s", slash, i+1, want.guard, strings.TrimSpace(line))
					}
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for site, n := range found {
		want, ok := connectionSites[site]
		switch {
		case !ok:
			t.Errorf("%s (%d times) is a new connection site: route it through core.DialContext or core.GuardedDialer, or list it in connectionSites with the reason it is not guarded", site, n)
		case want.count != n:
			t.Errorf("%s is found %d times, the list says %d", site, n, want.count)
		}
	}
	for site, want := range connectionSites {
		if found[site] == 0 {
			t.Errorf("%s is listed (%s) and not found", site, want.why)
		}
		// A site that claims to be guarded names the guard in its file.
		file, _, _ := strings.Cut(site, "|")
		data, err := os.ReadFile(filepath.Join("..", strings.TrimPrefix(file, "internal/")))
		if err != nil {
			t.Error(err)
		} else if want.guard != "" && want.guard != "-" && !strings.Contains(string(data), want.guard) {
			t.Errorf("%s is listed as guarded by %s and its file does not use it", site, want.guard)
		}
	}
}
