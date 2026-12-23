package core_test

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/receivers"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

func TestPublicAddress(t *testing.T) {
	for address, want := range map[string]bool{
		"1.1.1.1": true, "2606:4700:4700::1111": true,
		"127.0.0.1": false, "::1": false, "0.0.0.0": false, "::": false,
		"10.0.0.1": false, "172.16.0.1": false, "192.168.1.10": false,
		"100.64.0.1": false, "169.254.169.254": false, "fe80::1": false,
		"fd00::1": false, "224.0.0.1": false, "255.255.255.255": false,
		"::ffff:192.168.1.10": false, "64:ff9b::a00:1": false,
		"fec0::1": false, "2001::1": false, "::192.168.1.10": false,
	} {
		if got := core.PublicAddress(netip.MustParseAddr(address)); got != want {
			t.Errorf("publicAddress(%s) = %t", address, got)
		}
	}
}

// Off unless set. When on, a private address is refused unless it is listed,
// and the refusal is not retried.
func TestBlockPrivateAddresses(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer server.Close()
	for name, c := range map[string]struct {
		block   bool
		allow   []string
		refused bool
	}{
		"off":            {false, nil, false},
		"on":             {true, nil, true},
		"address":        {true, []string{"127.0.0.1"}, false},
		"range":          {true, []string{"127.0.0.0/8"}, false},
		"something else": {true, []string{"tar1090", "192.168.0.0/16"}, true},
	} {
		testutil.UseConfig(t, config.Config{ACARSProcessorSettings: core.ACARSProcessorSettings{
			BlockPrivateAddresses: c.block, AllowedPrivateAddresses: c.allow,
		}})
		// A connection left open would not be dialled again.
		core.HTTPClient.CloseIdleConnections()
		core.BaseTransport().(testutil.GuardTransport).Loopback.(*http.Transport).CloseIdleConnections()
		req, err := core.NewRequest(http.MethodGet, server.URL, nil)
		if err != nil {
			t.Fatal(err)
		}
		_, _, err = core.DoRequest(req, core.ReplyLimit)
		if errors.Is(err, core.ErrBlockedAddress) != c.refused || !c.refused && err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if _, retry := core.ShouldRetry(err, true); retry {
			t.Errorf("%s: would be retried", name)
		}
	}
}

// A listed host name is allowed whatever it resolves to.
func TestAllowedHostName(t *testing.T) {
	allow := []string{"Tar1090.", "10.0.0.0/8"}
	for host, want := range map[string]bool{"tar1090": true, "TAR1090.": true, "other": false} {
		if got := core.AllowedHost(host, allow); got != want {
			t.Errorf("allowedHost(%s) = %t", host, got)
		}
	}
}

// An entry that could never match is an error: a range that is not one, or a
// port, which the list does not take.
func TestAllowedPrivateAddressesAreChecked(t *testing.T) {
	for entry, ok := range map[string]bool{
		"tar1090": true, "192.168.1.5": true, "10.0.0.0/8": true, "::1": true, "fd00::/8": true,
		"10.0.0.0/33": false, "tar1090:80": false, "192.168.1.5:8080": false, "[::1]:80": false,
		"[::1]": false, "http://tar1090": false,
	} {
		err := config.CheckSettings(core.ACARSProcessorSettings{AllowedPrivateAddresses: []string{entry}})
		if (err == nil) != ok || err != nil && !strings.Contains(err.Error(), entry) {
			t.Errorf("%s: %v", entry, err)
		}
	}
}

// A Discord URL that is not a Discord webhook is warned about and still used.
func TestDiscordURLWarning(t *testing.T) {
	for address, ok := range map[string]bool{
		"https://discord.com/api/webhooks/1/made-up":         true,
		"https://discordapp.com/api/webhooks/1/made-up":      true,
		"https://ptb.discord.com/api/webhooks/1/made-up":     true,
		"https://canary.discordapp.com/api/v10/webhooks/1/x": true,
		"http://discord.com/api/webhooks/1/made-up":          false,
		"https://discord.com.example.org/api/webhooks/1/x":   false,
		"https://example.org/api/webhooks/1/made-up":         false,
		"https://discord.com/channels/1/2":                   false,
		"https://discord.com:8443/api/webhooks/1/made-up":    false,
	} {
		c := config.Config{Steps: []config.ProcessingStep{{Send: receivers.ReceiverStep{Discord: receivers.DiscordReceiver{URL: address}}}}}
		warned := slices.ContainsFunc(config.StepWarnings(c), func(w string) bool {
			if strings.Contains(w, "made-up") {
				t.Errorf("the warning repeats the URL: %s", w)
			}
			return strings.Contains(w, "Discord webhook")
		})
		if warned == ok {
			t.Errorf("%s: warned %t", address, warned)
		}
		if err := config.CheckOptions(c); err != nil {
			t.Errorf("%s: %v", address, err)
		}
	}
}

// getsThrough tells whether a new connection to address is made.
func getsThrough(t *testing.T, address string) error {
	t.Helper()
	core.BaseTransport().(testutil.GuardTransport).Loopback.(*http.Transport).CloseIdleConnections()
	req, err := core.NewRequest(http.MethodGet, address, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = core.DoRequest(req, core.ReplyLimit)
	return err
}

// net/http dials on goroutines of its own, which may still be running when the
// request is over, so a dial must not read the settings: it goes by a copy made
// when they were loaded.
func TestDialDoesNotReadTheSettings(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer server.Close()
	testutil.UseConfig(t, config.Config{ACARSProcessorSettings: core.ACARSProcessorSettings{BlockPrivateAddresses: true}})
	core.Settings.BlockPrivateAddresses = false
	if err := getsThrough(t, server.URL); !errors.Is(err, core.ErrBlockedAddress) {
		t.Errorf("the dial read the settings: %v", err)
	}
}

// Loading a config is what puts BlockPrivateAddresses into effect.
func TestLoadedConfigGuardsDials(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer server.Close()
	testutil.UseConfig(t, config.Config{})
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("ACARSProcessorSettings:\n  BlockPrivateAddresses: true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := core.ConfigFilePath
	t.Cleanup(func() { core.ConfigFilePath = old })
	core.ConfigFilePath = path
	if _, err := config.LoadConfig(); err != nil {
		t.Fatal(err)
	}
	if err := getsThrough(t, server.URL); !errors.Is(err, core.ErrBlockedAddress) {
		t.Errorf("not refused: %v", err)
	}
}

// DenyDials refuses a connection through the program's dialer, even to a listed
// address, and loading the settings again lifts it.
func TestDenyDialsRefusesEveryConnection(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			_ = c.Close()
		}
	}()
	testutil.UseConfig(t, config.Config{ACARSProcessorSettings: core.ACARSProcessorSettings{
		BlockPrivateAddresses: true, AllowedPrivateAddresses: []string{"127.0.0.1"},
	}})
	dial := func() error {
		c, err := core.DialContext(context.Background(), "tcp", l.Addr().String())
		if err == nil {
			_ = c.Close()
		}
		return err
	}
	if err := dial(); err != nil {
		t.Fatalf("a listed address before the deny: %v", err)
	}
	core.DenyDials()
	if err := dial(); !errors.Is(err, core.ErrBlockedAddress) {
		t.Errorf("after the deny: %v", err)
	}
	d := core.GuardedDialer(core.Dialer, "example.test")
	if c, err := d.Dial("tcp", l.Addr().String()); err == nil {
		_ = c.Close()
		t.Error("the guarded dialer connected after the deny")
	}
}
