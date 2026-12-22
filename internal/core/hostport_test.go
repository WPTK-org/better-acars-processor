package core

import "testing"

func TestHostPort(t *testing.T) {
	for host, want := range map[string]string{
		"acarshub":    "acarshub:15550",
		"192.0.2.10":  "192.0.2.10:15550",
		"::1":         "[::1]:15550",
		"[::1]":       "[::1]:15550",
		"2001:db8::2": "[2001:db8::2]:15550",
	} {
		if got := HostPort(host, 15550); got != want {
			t.Errorf("HostPort(%q, 15550) = %q, want %q", host, got, want)
		}
	}
}
