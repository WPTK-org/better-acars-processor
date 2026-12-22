package main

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
	"syscall"
)

// errBlockedAddress is a call that BlockPrivateAddresses stopped.
var errBlockedAddress = errors.New("private address refused by BlockPrivateAddresses; list it in AllowedPrivateAddresses to allow it")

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

func publicAddress(ip netip.Addr) bool {
	ip = ip.Unmap()
	return ip.IsGlobalUnicast() && !ip.IsPrivate() &&
		!slices.ContainsFunc(specialRanges, func(p netip.Prefix) bool { return p.Contains(ip) })
}

// allowedHost is whether the name or address in a URL is listed.
func allowedHost(host string, allowed []string) bool {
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

// guardedDial is the DialContext of every outside HTTP call. With
// BlockPrivateAddresses on it checks the address actually being connected to,
// so a name that leads to a private address is refused too. Through an HTTP
// proxy that address is the proxy's.
func guardedDial(dialer net.Dialer) func(context.Context, string, string) (net.Conn, error) {
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		settings := config.ACARSProcessorSettings
		host, _, err := net.SplitHostPort(address)
		if !settings.BlockPrivateAddresses || err == nil && allowedHost(host, settings.AllowedPrivateAddresses) {
			return dialer.DialContext(ctx, network, address)
		}
		checked := dialer
		checked.Control = func(_, resolved string, _ syscall.RawConn) error {
			to, err := netip.ParseAddrPort(resolved)
			if err != nil || !publicAddress(to.Addr()) && !allowedIP(to.Addr(), settings.AllowedPrivateAddresses) {
				return errBlockedAddress
			}
			return nil
		}
		return checked.DialContext(ctx, network, address)
	}
}

// checkAllowedAddresses reports entries that could never match: a range that is
// not one, or one with a port or brackets.
func checkAllowedAddresses(allowed []string) (errs error) {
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

// isDiscordWebhook is whether the address is one Discord gives out.
func isDiscordWebhook(address string) bool {
	u, err := url.Parse(address)
	return err == nil && u.Scheme == "https" && (u.Port() == "" || u.Port() == "443") &&
		slices.Contains(discordHosts, strings.ToLower(u.Hostname())) && discordWebhookPath.MatchString(u.Path)
}
