package core_test

import (
	"context"
	"errors"
	"go/parser"
	"go/scanner"
	"go/token"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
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
		// These two are clients of other people's libraries.
		"Mastodon": func(*testing.T) error {
			return testutil.Send(receivers.MastodonReceiver{Server: web.URL, AccessToken: "made-up"}, core.NewStore(), testutil.ReceivedMessage())
		},
		"New Relic": func(t *testing.T) error {
			testutil.UseNewRelicAt(t, web.URL)
			state := core.NewStore()
			t.Cleanup(state.Close)
			return testutil.Send(receivers.NewRelicReceiver{APIKey: "made-up"}, state, testutil.ReceivedMessage())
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
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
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
	// wide says the guard is wired in the same function, not on the line of the
	// site or in the statement before it: the site builds a client, a transport
	// or a dialer that is given its guard around it, or dials a dialer that got
	// its Control a few lines up. The rest are checked by that narrower rule.
	wide bool
	why  string
}{
	"internal/core/httpclient.go|http.Client{":                 {1, "-", false, "HTTPClient: the transport it is given is the default one, which dials through guardedDial (the rows below)"},
	"internal/core/httpclient.go|http.DefaultTransport":        {1, "guardedDial", true, "its DialContext is guardedDial"},
	"internal/core/httpclient.go|.(*http.Transport)":           {1, "guardedDial", true, "as above"},
	"internal/core/httpclient.go|net.Dialer{":                  {1, "guardedDial", true, "the dialer that guardedDial wraps"},
	"internal/core/retry.go|http.DefaultTransport":             {1, "-", false, "the transport of HTTPClient, as above"},
	"internal/core/llm.go|http.Client{":                        {2, "currentDialRules", true, "the language model client checks the address it connects to"},
	"internal/core/llm.go|http.Transport{":                     {1, "currentDialRules", true, "as above"},
	"internal/core/llm.go|net.Dialer{":                         {1, "currentDialRules", true, "as above"},
	"internal/core/llm.go|.DialContext(":                       {1, "currentDialRules", true, "as above"},
	"internal/core/llm_azure.go|http.Client{":                  {1, "guardedDial", true, "the Entra ID token client dials through guardedDial, except a managed identity endpoint, which is reached directly on purpose"},
	"internal/core/llm_azure.go|http.Transport{":               {1, "guardedDial", true, "as above"},
	"internal/core/llm_azure.go|net.Dialer{":                   {1, "guardedDial", true, "as above"},
	"internal/core/llm_azure.go|.DialContext(":                 {1, "guardedDial", true, "as above: the direct dial of a link-local sign-in endpoint is limited to local addresses"},
	"internal/core/llm_bedrock.go|http.Client{":                {1, "-", false, "a copy of the language model client's guarded transport"},
	"internal/core/llm_bedrock.go|.(*http.Transport)":          {1, "-", false, "as above: what it dials with is kept for every address but AWS's fixed metadata addresses"},
	"internal/core/llm_bedrock.go|net.Dialer{":                 {1, "-", false, "reaches only AWS's fixed metadata addresses, for an instance's role"},
	"internal/core/llm_bedrock.go|.DialContext(":               {1, "-", false, "as above"},
	"internal/core/guard.go|.DialContext(":                     {1, "GuardedDialer", false, "the guard itself: a dialer with the Control that checks the address"},
	"internal/core/settings.go|net.Dialer{":                    {1, "-", false, "Dialer, the base of the guarded dialers"},
	"internal/core/guard.go|net.Dialer":                        {3, "GuardedDialer", true, "takes a dialer and gives it back with its Control"},
	"internal/receivers/receiver_forward.go|.DialContext(":     {1, "core.DialContext", false, "Forward"},
	"internal/receivers/receiver_mqtt.go|.DialContext(":        {2, "core.GuardedDialer", false, "mqtt.DialContext with a guarded dialer, and the websocket dial"},
	"internal/receivers/receiver_mqtt.go|tls.Client(":          {1, "core.GuardedDialer", true, "runs over the connection that the guarded websocket dial made"},
	"internal/receivers/receiver_mqtt.go|websocket.NewClient(": {1, "core.GuardedDialer", true, "as above"},
	"internal/app/source_acarshub.go|.DialContext(":            {1, "", false, "a source: it connects to the person's own decoder or hub, which is usually on the same network, and BlockPrivateAddresses is about what the program sends out"},
	"internal/app/replaychild.go|http.DefaultTransport":        {1, "", false, "the replay helper replaces the transport of every outside call with one that refuses it: it has no network"},
	"internal/app/healthcheck.go|http.Client{":                 {1, "", false, "-healthcheck asks this program's own server on loopback"},
	"internal/app/healthcheck.go|http.Transport{":              {1, "", false, "as above"},
}

// connectionPatterns are what makes a connection. Each is looked for in code
// with the comments and the text of literals blanked, and a place that one of
// the earlier patterns found is not counted again by a later one: `net.Dial(`
// is the first, not also `.Dial(`. A pointer to a client that was made elsewhere
// is no site, so `*http.Client` is left out.
var connectionPatterns = []*regexp.Regexp{
	regexp.MustCompile(`http\.Client\{`), regexp.MustCompile(`http\.Transport\{`), regexp.MustCompile(`net\.Dialer\{`),
	regexp.MustCompile(`\.DialContext\(`), regexp.MustCompile(`http\.DefaultClient`), regexp.MustCompile(`http\.DefaultTransport`),
	regexp.MustCompile(`tls\.Dial`), regexp.MustCompile(`net\.Dial\(`),
	// DialTimeout, DialUDP, DialTCP, DialIP, DialUnix and the Dial of a net.Dialer that was declared as a variable.
	regexp.MustCompile(`net\.Dial[A-Z]\w*\(`), regexp.MustCompile(`\.Dial\(`),
	regexp.MustCompile(`http\.(Get|Post|Head|PostForm)\(`), regexp.MustCompile(`websocket\.Dial`),
	regexp.MustCompile(`tls\.Client\(`), regexp.MustCompile(`websocket\.NewClient\(`),
	// What changes or copies a transport first asserts that it is one.
	regexp.MustCompile(`\.\(\*http\.Transport\)`),
	// A dialer, client or transport that is declared or made with new, empty.
	regexp.MustCompile(`net\.Dialer`), regexp.MustCompile(`(new\(|\bvar \w+ |^\s+\w+ +)http\.(Client|Transport)\b`),
}

// clientTypeLiteral is the one use of `http.Client{` that makes no client: the
// literal of a map or slice whose elements are clients, which holds clients that
// are made where they are built. It is counted, and its guard is not looked for.
var clientTypeLiteral = regexp.MustCompile(`\]\*http\.Client\{`)

// codeOf is src with every comment, string and character literal blanked to
// spaces, with the lines and columns as they were, so that a mention of a guard
// in a comment or a string is not taken for a use of it.
func codeOf(src []byte) []byte {
	out := slices.Clone(src)
	fset := token.NewFileSet()
	file := fset.AddFile("", fset.Base(), len(src))
	var sc scanner.Scanner
	sc.Init(file, src, nil, scanner.ScanComments)
	for {
		pos, tok, lit := sc.Scan()
		if tok == token.EOF {
			return out
		}
		if tok != token.COMMENT && tok != token.STRING && tok != token.CHAR {
			continue
		}
		start := file.Offset(pos)
		// The text of a token is lit, except that a comment's carriage returns are dropped.
		for k := start; k < len(out) && k < start+len(lit); k++ {
			if out[k] != '\n' && out[k] != '\r' {
				out[k] = ' '
			}
		}
	}
}

// continues says that a line of code does not end its statement: it ends in an
// operator or an opening bracket that wants more. A line ending in ++ or -- is
// complete, so is a case label, and one ending in { opens a block, which ends the window.
func continues(line string) bool {
	line = strings.TrimSpace(line)
	if line == "" || strings.HasSuffix(line, "++") || strings.HasSuffix(line, "--") || strings.HasPrefix(line, "case ") || line == "default:" {
		return false
	}
	return strings.ContainsRune(",(.=&|+-*/:", rune(line[len(line)-1]))
}

// declarationAt is the code of the top-level declaration that holds lines[i]:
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

// statementsAround is the code of the statement that holds lines[i] up to that
// line, and of the statement before it: where a dial is guarded, the guard is
// named in one of those two.
func statementsAround(lines []string, i int) string {
	prevCode := func(j int) int {
		for j--; j >= 0 && strings.TrimSpace(lines[j]) == ""; j-- {
		}
		return j
	}
	startOf := func(j int) int {
		for {
			p := prevCode(j)
			if p < 0 || !continues(lines[p]) {
				return j
			}
			j = p
		}
	}
	start := startOf(i)
	if before := prevCode(start); before >= 0 {
		start = startOf(before)
	}
	return strings.Join(lines[start:i+1], "\n")
}

// connectionHit is one place in a source that makes a connection.
type connectionHit struct {
	line    int
	pattern string
	text    string
	// around is the line and the statement before it, and declaration the whole
	// function or variable, as code.
	around, declaration string
	// typeLiteral is the literal of a map or slice of clients.
	typeLiteral bool
}

// connectionHits finds the connection sites of a source, each once.
func connectionHits(src []byte) (hits []connectionHit, code []byte) {
	code = codeOf(src)
	lines := strings.Split(string(code), "\n")
	for i, line := range lines {
		var claimed [][2]int
		for _, pattern := range connectionPatterns {
			for _, at := range pattern.FindAllStringIndex(line, -1) {
				if slices.ContainsFunc(claimed, func(c [2]int) bool { return at[0] < c[1] && c[0] < at[1] }) {
					continue
				}
				claimed = append(claimed, [2]int{at[0], at[1]})
				hits = append(hits, connectionHit{
					line: i + 1, pattern: pattern.String(), text: strings.TrimSpace(line),
					around: statementsAround(lines, i), declaration: declarationAt(lines, i),
					typeLiteral: pattern.String() == `http\.Client\{` && clientTypeLiteral.MatchString(line),
				})
			}
		}
	}
	return hits, code
}

func TestEveryConnectionSiteIsDecided(t *testing.T) {
	found := map[string]int{}
	code := map[string][]byte{}
	err := filepath.WalkDir("..", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		slash := filepath.ToSlash(path)
		if d.IsDir() && (d.Name() == "testutil" || d.Name() == "testdata") {
			return filepath.SkipDir
		}
		if d.IsDir() || !strings.HasSuffix(slash, ".go") || strings.HasSuffix(slash, "_test.go") {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		file := "internal/" + strings.TrimPrefix(slash, "../")
		hits, blanked := connectionHits(data)
		code[file] = blanked
		for _, hit := range hits {
			site := file + "|" + strings.ReplaceAll(hit.pattern, `\`, "")
			found[site]++
			// The guard is named on the line of the site or in the statement before
			// it, in code: not in a comment, and not elsewhere in the function or
			// the file, where a guarded dial must not excuse an unguarded one.
			want, ok := connectionSites[site]
			if !ok || want.guard == "" || want.guard == "-" || hit.typeLiteral {
				continue
			}
			around := hit.around
			if want.wide {
				around = hit.declaration
			}
			if !strings.Contains(around, want.guard) {
				t.Errorf("%s:%d: the code around it does not name %s: %s", slash, hit.line, want.guard, hit.text)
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
		// A site that claims to be guarded names the guard in its file's code.
		file, _, _ := strings.Cut(site, "|")
		if want.guard != "" && want.guard != "-" && !strings.Contains(string(code[file]), want.guard) {
			t.Errorf("%s is listed as guarded by %s and its file does not use it", site, want.guard)
		}
	}
}

// The walk is not fooled: it counts a dial once, ignores a guard that is only
// mentioned, and looks at the statement of the dial and not at the whole function.
func TestConnectionWalkIsStrict(t *testing.T) {
	src := []byte(`package x

// guardedDial is mentioned here, in a comment.
func both() {
	a := core.GuardedDialer(core.Dialer, host)
	a.DialContext(ctx, "tcp", addr)

	b := net.Dialer{}
	_ = "guardedDial in a string"
	b.DialContext(ctx, "tcp", addr) // GuardedDialer in a comment
	net.Dial("tcp", addr)
}

var clients = map[bool]*http.Client{false: nil}
`)
	hits, _ := connectionHits(src)
	var texts []string
	for _, h := range hits {
		texts = append(texts, h.text)
	}
	// net.Dialer{, two DialContext, one net.Dial( (once, not also .Dial( ), one client literal.
	if len(hits) != 5 {
		t.Fatalf("%d hits: %q", len(hits), texts)
	}
	byLine := map[int]connectionHit{}
	for _, h := range hits {
		byLine[h.line] = h
	}
	if !strings.Contains(byLine[6].around, "GuardedDialer") {
		t.Errorf("the guard on the statement before is not seen: %q", byLine[6].around)
	}
	if strings.Contains(byLine[10].around, "GuardedDialer") || strings.Contains(byLine[10].around, "guardedDial") {
		t.Errorf("a guard in a comment or a string counts: %q", byLine[10].around)
	}
	// The function holds a guard further up; the unguarded dial after it is not excused by it.
	if strings.Contains(byLine[11].around, "GuardedDialer") || !strings.Contains(byLine[11].declaration, "GuardedDialer") {
		t.Errorf("net.Dial: around %q", byLine[11].around)
	}
	if !byLine[14].typeLiteral {
		t.Error("the client map is not seen as a type literal")
	}
}

// Each of these makes a connection, or a client with rules of its own.
func TestConnectionWalkFindsEveryForm(t *testing.T) {
	for _, line := range []string{
		"var d net.Dialer", "d := new(net.Dialer)", "d := &net.Dialer{}", "var c http.Client", "c := new(http.Client)", "t := new(http.Transport)",
		"c := &http.Client{}", "c := tls.Client(conn, nil)", "ws, err := websocket.NewClient(config, conn)", "t := rt.(*http.Transport)",
		`c, err := net.DialTimeout("tcp", addr, 0)`, `c, err := tls.Dial("tcp", addr, nil)`, "r, err := http.Get(url)", "c := http.DefaultClient",
	} {
		if hits, _ := connectionHits([]byte("package x\n\nfunc f() {\n\t" + line + "\n}\n")); len(hits) != 1 {
			t.Errorf("%q is found %d times", line, len(hits))
		}
	}
	if hits, _ := connectionHits([]byte("package x\n\ntype client struct {\n\thttp http.Client\n\tshared *http.Client\n}\n")); len(hits) != 1 {
		t.Errorf("a client in a struct is found %d times, want once, and not the pointer", len(hits))
	}
}

// libraries is every module that the program itself is built with, and for one that
// makes connections of its own accord, what keeps them to the rules. A new one is a
// decision too. "" is a library that reaches nothing.
var libraries = map[string]string{
	"cloud.google.com/go/compute/metadata":          "asks Google's metadata server with a client of its own: that is a fixed address on the machine's own link, as for AWS",
	"github.com/Azure/azure-sdk-for-go":             "is given the client of llm_azure.go",
	"github.com/aws/aws-sdk-go-v2":                  "is given the client of llm_bedrock.go",
	"github.com/aws/smithy-go":                      "",
	"github.com/at-wat/mqtt-go":                     "is given a connection or a guarded dialer",
	"github.com/go-sql-driver/mysql":                "connects to the person's own database, which is usually on the same network, and BlockPrivateAddresses is about what the program sends out",
	"github.com/mattn/go-mastodon":                  "is given a copy of HTTPClient",
	"github.com/newrelic/newrelic-telemetry-sdk-go": "is given a transport that uses that of HTTPClient",
	"golang.org/x/net/websocket":                    "is given a connection",
	"golang.org/x/oauth2":                           "takes the client from the context",
	"gorm.io/driver/mysql":                          "as github.com/go-sql-driver/mysql",
	"github.com/adrg/strutil":                       "",
	"github.com/dlclark/regexp2":                    "",
	"github.com/expr-lang/expr":                     "",
	"github.com/fatih/color":                        "",
	"github.com/grafana/sobek":                      "",
	"github.com/invopop/jsonschema":                 "",
	"github.com/jftuga/geodist":                     "",
	"github.com/mattn/go-isatty":                    "",
	"github.com/mcuadros/go-defaults":               "",
	"github.com/ncruces/go-sqlite3":                 "",
	"github.com/sirupsen/logrus":                    "",
	"github.com/tidwall/words":                      "",
	"golang.org/x/sys":                              "",
	"gomodules.xyz/envsubst":                        "",
	"gopkg.in/yaml.v3":                              "",
	"gorm.io/gorm":                                  "",
	"sigs.k8s.io/yaml":                              "",
	"software.sslmate.com/src/go-pkcs12":            "",
}

// The walk above cannot see a connection that a library makes.
func TestEveryLibraryIsDecided(t *testing.T) {
	used := map[string]bool{}
	err := filepath.WalkDir(testutil.Repo(""), func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && (d.Name() == "testutil" || d.Name() == "node_modules" || strings.HasPrefix(d.Name(), ".")) {
			return filepath.SkipDir
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		for _, spec := range file.Imports {
			name := strings.Trim(spec.Path.Value, `"`)
			if first, _, _ := strings.Cut(name, "/"); !strings.Contains(first, ".") || strings.HasPrefix(name, "github.com/WPTK-org/better-acars-processor/") {
				continue
			}
			decided := false
			for library := range libraries {
				if name == library || strings.HasPrefix(name, library+"/") {
					decided, used[library] = true, true
				}
			}
			if !decided {
				t.Errorf("%s imports %s: list it in libraries, with what keeps its connections to the rules if it makes any", path, name)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for library := range libraries {
		if !used[library] {
			t.Errorf("%s is listed and not used", library)
		}
	}
}

// A connection kept open for reuse does not outlast the run: a Reload that turns
// BlockPrivateAddresses on stops the run, which closes what Forward and MQTT kept,
// and the next send dials again, through the guard, and is refused for a private
// address.
func TestStopClosesKeptConnections(t *testing.T) {
	t.Run("Forward", func(t *testing.T) {
		testutil.UseConfig(t, config.Config{})
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = l.Close() })
		ended := make(chan struct{})
		go func() {
			c, err := l.Accept()
			if err != nil {
				return
			}
			// Ends when the program closes its end.
			_, _ = io.Copy(io.Discard, c)
			close(ended)
		}()
		forward := receivers.ForwardReceiver{Address: l.Addr().String(), Protocol: "tcp"}
		send := func(state *core.Store) error {
			_, err := forward.Send(state, core.Delivery{Message: testutil.ReceivedMessage(), Raw: []byte("{}")})
			return err
		}
		first := core.NewStore()
		if err := send(first); err != nil {
			t.Fatal(err)
		}
		first.Close()
		select {
		case <-ended:
		case <-time.After(5 * time.Second):
			t.Fatal("Stop left the Forward connection open")
		}
		useBlock(t)
		second := core.NewStore()
		t.Cleanup(second.Close)
		if err := send(second); !refused(err) {
			t.Errorf("after the block was turned on, a send was not refused: %v", err)
		}
	})
	t.Run("MQTT", func(t *testing.T) {
		testutil.UseConfig(t, config.Config{})
		b := testutil.NewFakeBroker(t)
		first := core.NewStore()
		if err := testutil.Send(receivers.MQTTReceiver{Broker: b.Address, TopicPrefix: "guard"}, first, testutil.ReceivedMessage()); err != nil {
			t.Fatal(err)
		}
		<-b.Connects
		first.Close()
		// The connection the Store kept ends when the Store is closed.
		select {
		case <-b.Ended:
		case <-time.After(5 * time.Second):
			t.Fatal("closing the Store left the MQTT connection open")
		}
		useBlock(t)
		if err := sendMQTT(t, b.Address); !refused(err) {
			t.Errorf("after the block was turned on, a send was not refused: %v", err)
		}
		select {
		case <-b.Connects:
			t.Error("the broker was connected to again after the block was turned on")
		default:
		}
	})
}

// A line that ends a statement ends the window of the guard that is looked for:
// a counter or a block opener before a dial is not part of its statement, so a
// guard named there does not excuse it.
func TestConnectionWindowEndsAtACompleteLine(t *testing.T) {
	for _, tc := range []struct {
		name, before string
	}{
		{"increment", "n++"},
		{"decrement", "i--"},
		{"block opener", "if ok {"},
		{"case", "case x:"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := []byte("package x\n\nfunc f() {\n\tg := core.GuardedDialer(core.Dialer, host)\n\t" + tc.before + "\n\tnet.Dial(\"tcp\", addr)\n}\n")
			hits, _ := connectionHits(src)
			if len(hits) != 1 {
				t.Fatalf("%d hits", len(hits))
			}
			if strings.Contains(hits[0].around, "GuardedDialer") {
				t.Errorf("the guard two statements away is seen: %q", hits[0].around)
			}
		})
	}
	// An operator that wants more still joins its lines.
	src := []byte("package x\n\nfunc f() {\n\tg := core.GuardedDialer(core.Dialer, host)\n\td := g +\n\t\tnet.Dial(\"tcp\", addr)\n}\n")
	hits, _ := connectionHits(src)
	if len(hits) != 1 || !strings.Contains(hits[0].around, "GuardedDialer") {
		t.Errorf("a continued statement is cut: %+v", hits)
	}
}
