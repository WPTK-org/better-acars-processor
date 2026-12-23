package core

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
)

// ErrBlockedAddress is a call that BlockPrivateAddresses stopped.
var ErrBlockedAddress = errors.New("private address refused by BlockPrivateAddresses; list it in AllowedPrivateAddresses to allow it")

// Ranges that are not on the public internet, beyond what netip knows: this
// network, carrier NAT (also Tailscale), protocol assignments, benchmarking,
// reserved, the old IPv6 site-local range, and the IPv6 forms that carry an IPv4
// address (Teredo and IPv4-compatible among them).
var specialRanges = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("64:ff9b::/96"),
	netip.MustParsePrefix("64:ff9b:1::/48"),
	netip.MustParsePrefix("2002::/16"),
	netip.MustParsePrefix("2001::/32"),
	netip.MustParsePrefix("fec0::/10"),
	netip.MustParsePrefix("::/96"),
}

func PublicAddress(ip netip.Addr) bool {
	ip = ip.Unmap()
	return ip.IsGlobalUnicast() && !ip.IsPrivate() &&
		!slices.ContainsFunc(specialRanges, func(p netip.Prefix) bool { return p.Contains(ip) })
}

// AllowedHost is whether the name or address in a URL is listed.
func AllowedHost(host string, allowed []string) bool {
	host = strings.TrimSuffix(host, ".")
	return slices.ContainsFunc(allowed, func(a string) bool {
		return strings.EqualFold(strings.TrimSuffix(a, "."), host)
	})
}

// allowedIP is whether the address a name led to is listed.
func allowedIP(ip netip.Addr, allowed []string) bool {
	ip = ip.Unmap()
	return slices.ContainsFunc(allowed, func(a string) bool {
		if prefix, err := netip.ParsePrefix(a); err == nil {
			return prefix.Contains(ip)
		}
		listed, err := netip.ParseAddr(a)
		return err == nil && listed.Unmap() == ip
	})
}

// dialRules is what a dial is checked against.
type dialRules struct {
	block   bool
	allowed []string
	// deny refuses every dial, whatever the address.
	deny bool
}

// net/http dials on goroutines of its own, which may still be running when the
// request they were started for is over. So a dial never reads Settings: it
// goes by this copy, which nothing changes once it is stored.
var rules atomic.Pointer[dialRules]

// SetDialRules puts BlockPrivateAddresses and AllowedPrivateAddresses into
// effect. It is called whenever the settings are loaded.
func SetDialRules(s ACARSProcessorSettings) {
	rules.Store(&dialRules{block: s.BlockPrivateAddresses, allowed: slices.Clone(s.AllowedPrivateAddresses)})
}

// DenyDials makes every connection through GuardedDialer, GuardedDial and
// DialContext fail until the settings are loaded again: for a process that must
// reach nothing. A connection made by other means is not covered.
func DenyDials() {
	r := currentDialRules()
	r.deny = true
	rules.Store(&r)
}

// allows tells whether a dial may go to ip, to which host led.
func (r dialRules) allows(host string, ip netip.Addr) bool {
	return !r.deny && (!r.block || AllowedHost(host, r.allowed) || PublicAddress(ip) || allowedIP(ip, r.allowed))
}

func currentDialRules() dialRules {
	if r := rules.Load(); r != nil {
		return *r
	}
	return dialRules{}
}

// GuardedDialer is d with BlockPrivateAddresses in effect for a connection to
// host: when it is on, the address actually being connected to is checked, so a
// name that leads to a private address is refused too. Through an HTTP proxy
// that address is the proxy's. The rules are read now, so make the dialer for
// each connection.
func GuardedDialer(d net.Dialer, host string) net.Dialer {
	rules := currentDialRules()
	if !rules.deny && (!rules.block || AllowedHost(host, rules.allowed)) {
		return d
	}
	d.Control = func(_, resolved string, _ syscall.RawConn) error {
		to, err := netip.ParseAddrPort(resolved)
		if err != nil || !rules.allows(host, to.Addr()) {
			return ErrBlockedAddress
		}
		return nil
	}
	return d
}

// guardedDial is the DialContext of every outside HTTP call.
func guardedDial(dialer net.Dialer) func(context.Context, string, string) (net.Conn, error) {
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		host, _, _ := net.SplitHostPort(address)
		checked := GuardedDialer(dialer, host)
		return checked.DialContext(ctx, network, address)
	}
}

// DialContext connects to address as the program's other outside calls do, so
// that a sink such as Forward obeys BlockPrivateAddresses.
func DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	return guardedDial(Dialer)(ctx, network, address)
}

// CheckAllowedAddresses reports entries that could never match: a range that is
// not one, or one with a port or brackets.
func CheckAllowedAddresses(allowed []string) (errs error) {
	for _, a := range allowed {
		_, notRange := netip.ParsePrefix(a)
		_, _, noPort := net.SplitHostPort(a)
		if notRange != nil && strings.Contains(a, "/") || noPort == nil || strings.HasPrefix(a, "[") {
			errs = errors.Join(errs, fmt.Errorf("AllowedPrivateAddresses: %q is not a host name, address or range such as 192.168.1.0/24", a))
		}
	}
	return errs
}

var discordHosts = []string{
	"discord.com", "ptb.discord.com", "canary.discord.com",
	"discordapp.com", "ptb.discordapp.com", "canary.discordapp.com",
}

var discordWebhookPath = regexp.MustCompile(`^/api(/v[0-9]+)?/webhooks/`)

// IsDiscordWebhook is whether the address is one Discord gives out.
func IsDiscordWebhook(address string) bool {
	u, err := url.Parse(address)
	return err == nil && u.Scheme == "https" && (u.Port() == "" || u.Port() == "443") &&
		slices.Contains(discordHosts, strings.ToLower(u.Hostname())) && discordWebhookPath.MatchString(u.Path)
}
