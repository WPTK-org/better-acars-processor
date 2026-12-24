package config_test

import (
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
)

const twoProviders = `Steps:
  - Annotate:
      ADSBProviders:
        Providers:
          - Name: tar1090
            URL: http://tar1090.invalid/
          - Name: adsb.lol
            URL: https://lol.invalid/
            APIKey: lol-key
`

// The key of a provider stays with it when the list is put in another order.
func TestListKeepsItsSecretsInAnotherOrder(t *testing.T) {
	list := []any{"Steps", 0, "Annotate", "ADSBProviders", "Providers"}
	at := func(i int, name string) []any { return append(append([]any{}, list...), i, name) }
	number := func(n int) *int { return &n }
	remove := config.Op{Op: "deleteItem", Path: list, Index: number(0)}
	move := config.Op{Op: "moveItem", Path: list, From: number(1), To: number(0)}
	insert := config.Op{Op: "insertItem", Path: list, Index: number(0), Value: map[string]any{"Name": "adsb.fi"}}
	url := func(i int, to string) config.Op { return config.Op{Op: "set", Path: at(i, "URL"), Value: to} }
	for name, c := range map[string]struct {
		ops []config.Op
		// The key that is entered again, if one is.
		asks string
	}{
		"delete":            {[]config.Op{remove}, ""},
		"move":              {[]config.Op{move}, ""},
		"insert":            {[]config.Op{insert}, ""},
		"change the other":  {[]config.Op{move, url(1, "http://other.invalid/")}, ""},
		"delete and change": {[]config.Op{remove, url(0, "https://other.invalid/")}, "Steps[0].Annotate.ADSBProviders.Providers[0].APIKey"},
		// Without a URL, the name of a provider is which service the key is sent to.
		"another service":           {[]config.Op{{Op: "set", Path: at(1, "Name"), Value: "airplanes.live"}}, "Steps[0].Annotate.ADSBProviders.Providers[1].APIKey, Steps[0].Annotate.ADSBProviders.Providers[1].URL"},
		"the service of one no key": {[]config.Op{remove, insert, {Op: "set", Path: at(0, "Name"), Value: "airplanes.live"}}, ""},
		// The address of the provider that was in this place is not this key's.
		"move and take its address": {[]config.Op{move, url(0, "http://tar1090.invalid/")}, "Steps[0].Annotate.ADSBProviders.Providers[0].APIKey"},
		"take the other's address":  {[]config.Op{url(1, "http://tar1090.invalid/")}, "Steps[0].Annotate.ADSBProviders.Providers[1].APIKey"},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := config.ApplyOps([]byte(twoProviders), nil, nil, c.ops, t.TempDir())
			if c.asks != "" {
				if want := "enter again: " + c.asks; err == nil || err.Error() != want {
					t.Errorf("error %v, want %s", err, want)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(got.Data), "lol-key") {
				t.Errorf("the key is gone:\n%s", got.Data)
			}
		})
	}

	// In a draft that has another order, the address that the running config has in
	// this place is another provider's.
	moved, err := config.ApplyOps([]byte(twoProviders), nil, nil, []config.Op{move}, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = config.ApplyOps([]byte(twoProviders), moved.Data, moved.Table, []config.Op{url(0, "http://tar1090.invalid/")}, t.TempDir()); err == nil {
		t.Error("the key goes to the other provider's address")
	}

	// A key typed in this request goes where the request says, also when a later op keeps it.
	typed := []config.Op{url(0, "https://other.invalid/"), {Op: "set", Path: at(0, "APIKey"), Value: "typed"}, {Op: "set", Path: append(append([]any{}, list...), 0),
		Value: map[string]any{"Name": "adsb.lol", "URL": "https://third.invalid/", "APIKey": map[string]any{"$secret": "set"}}}}
	if _, err = config.ApplyOps([]byte(twoProviders), nil, nil, typed, t.TempDir()); err != nil {
		t.Errorf("a key typed in the same request: %v", err)
	}

	// Also when what was typed is what the list has already.
	same := []config.Op{{Op: "set", Path: list, Value: []any{
		map[string]any{"Name": "adsb.lol", "URL": "https://lol.invalid/", "APIKey": "lol-key"},
	}}, url(0, "https://other.invalid/")}
	if _, err = config.ApplyOps([]byte(twoProviders), nil, nil, same, t.TempDir()); err != nil {
		t.Errorf("the same key typed again: %v", err)
	}
}
