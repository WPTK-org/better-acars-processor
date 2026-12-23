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
	"internal/core/httpclient.go|http.Client{":             {1, "guardedDial", "HTTPClient: the default transport dials through guardedDial"},
	"internal/core/httpclient.go|http.DefaultTransport":    {1, "guardedDial", "its DialContext is guardedDial"},
	"internal/core/httpclient.go|net.Dialer{":              {1, "guardedDial", "the dialer that guardedDial wraps"},
	"internal/core/retry.go|http.DefaultTransport":         {1, "-", "the transport of HTTPClient, as above"},
	"internal/core/llm.go|http.Client{":                    {2, "currentDialRules", "the language model client checks the address it connects to"},
	"internal/core/llm.go|http.Transport{":                 {1, "currentDialRules", "as above"},
	"internal/core/llm.go|net.Dialer{":                     {1, "currentDialRules", "as above"},
	"internal/core/llm.go|.DialContext(":                   {1, "currentDialRules", "as above"},
	"internal/core/llm_azure.go|http.Client{":              {1, "guardedDial", "the Entra ID token client dials through guardedDial"},
	"internal/core/llm_azure.go|http.Transport{":           {1, "guardedDial", "as above"},
	"internal/core/llm_azure.go|net.Dialer{":               {1, "guardedDial", "as above"},
	"internal/core/llm_azure.go|.DialContext(":             {1, "guardedDial", "the platform sign-in reaches a local managed-identity endpoint directly, and every other address goes through guardedDial"},
	"internal/core/llm_bedrock.go|http.Client{":            {1, "", "the AWS credential client: it wraps the guarded transport and skips the guard only for AWS's fixed metadata addresses"},
	"internal/core/llm_bedrock.go|net.Dialer{":             {1, "", "as above: the direct dial to a metadata address"},
	"internal/core/llm_bedrock.go|.DialContext(":           {1, "", "as above"},
	"internal/core/guard.go|.DialContext(":                 {1, "Control", "the guard itself"},
	"internal/core/settings.go|net.Dialer{":                {1, "-", "Dialer, the base of the guarded dialers"},
	"internal/receivers/receiver_forward.go|.DialContext(": {1, "core.DialContext", "Forward"},
	"internal/receivers/receiver_mqtt.go|.DialContext(":    {2, "core.GuardedDialer", "mqtt.DialContext with a guarded dialer, and the websocket dial"},
	"internal/app/source_acarshub.go|.DialContext(":        {1, "", "a source: it connects to the person's own decoder or hub, which is usually on the same network, and BlockPrivateAddresses is about what the program sends out"},
	"internal/app/replaychild.go|http.DefaultTransport":    {1, "", "the replay helper replaces the transport of every outside call with one that refuses it: it has no network"},
	"internal/app/healthcheck.go|http.Client{":             {1, "", "-healthcheck asks this program's own server on loopback"},
	"internal/app/healthcheck.go|http.Transport{":          {1, "", "as above"},
}

var connectionPatterns = []*regexp.Regexp{
	regexp.MustCompile(`http\.Client\{`), regexp.MustCompile(`http\.Transport\{`), regexp.MustCompile(`net\.Dialer\{`),
	regexp.MustCompile(`\.DialContext\(`), regexp.MustCompile(`http\.DefaultClient`), regexp.MustCompile(`http\.DefaultTransport`),
	regexp.MustCompile(`tls\.Dial`), regexp.MustCompile(`net\.Dial\(`), regexp.MustCompile(`net\.DialTimeout`),
	regexp.MustCompile(`http\.(Get|Post|Head|PostForm)\(`), regexp.MustCompile(`websocket\.Dial`),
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
		for _, line := range strings.Split(string(data), "\n") {
			if trimmed := strings.TrimSpace(line); strings.HasPrefix(trimmed, "//") {
				continue
			}
			for _, pattern := range connectionPatterns {
				if n := len(pattern.FindAllString(line, -1)); n > 0 {
					found["internal/"+strings.TrimPrefix(slash, "../")+"|"+strings.ReplaceAll(pattern.String(), `\`, "")] += n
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
