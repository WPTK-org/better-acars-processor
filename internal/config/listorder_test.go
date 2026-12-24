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

// In the YAML of a step too, a secret that is kept is that of the same provider, or it is
// entered again.
func TestStepYAMLKeepsTheSecretsOfTheSameItem(t *testing.T) {
	const providers = `Steps:
  - Annotate:
      ADSBProviders:
        Providers:
          - Name: tar1090
            URL: http://one.invalid/
            PublicURL: https://map-one.invalid/
          - Name: tar1090
            URL: http://two.invalid/
            PublicURL: https://map-two.invalid/
          - Name: adsb.lol
            APIKey: key-three
          - Name: adsb.lol
            APIKey: key-four
`
	one := []string{"Name: tar1090", "URL: !kept", "PublicURL: https://map-one.invalid/"}
	two := []string{"Name: tar1090", "URL: !kept", "PublicURL: https://map-two.invalid/"}
	lol := []string{"Name: adsb.lol", "APIKey: !kept"}
	// has is what stands together in the draft, asks the first setting that is entered again.
	for name, c := range map[string]struct {
		items [][]string
		has   []string
		asks  string
	}{
		"nothing":              {[][]string{one, two, lol, lol}, []string{"one.invalid/ https://map-one", "two.invalid/ https://map-two", "adsb.lol key-three", "adsb.lol key-four"}, ""},
		"the first is out":     {[][]string{two}, []string{"two.invalid/ https://map-two"}, ""},
		"another order":        {[][]string{two, one}, []string{"two.invalid/ https://map-two", "one.invalid/ https://map-one"}, ""},
		"changed in place":     {[][]string{one, {"Name: tar1090", "URL: !kept"}, lol, lol}, []string{"one.invalid/ https://map-one", "tar1090 http://two.invalid/", "adsb.lol key-three"}, ""},
		"one of two alike":     {[][]string{one, two, lol}, nil, "2.APIKey"},
		"one more":             {[][]string{{"Name: adsb.fi"}, one, two}, []string{"one.invalid/ https://map-one", "two.invalid/ https://map-two"}, ""},
		"twice":                {[][]string{one, one, two, two, lol}, nil, "0.URL"},
		"moved up and changed": {[][]string{{"Name: tar1090", "URL: !kept", "PublicURL: https://map-two.invalid/", "Timeout: 5"}, {"Name: adsb.fi"}, lol, lol}, nil, "0.URL"},
	} {
		t.Run(name, func(t *testing.T) {
			text := "Annotate:\n  ADSBProviders:\n    Providers:\n"
			for _, item := range c.items {
				text += "      - " + strings.Join(item, "\n        ") + "\n"
			}
			zero := 0
			got, err := config.ApplyOps([]byte(providers), nil, nil, []config.Op{{Op: "setStepYAML", Index: &zero, YAML: text}}, t.TempDir())
			if c.asks != "" {
				if want := "enter again: Steps[0].Annotate.ADSBProviders.Providers[" + strings.Replace(c.asks, ".", "].", 1); err == nil || err.Error() != want {
					t.Errorf("error %v, want %s", err, want)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			flat := strings.Join(strings.Fields(strings.NewReplacer("Name:", "", "PublicURL:", "", "APIKey:", "", "URL:", "").Replace(string(got.Data))), " ")
			for _, want := range c.has {
				if !strings.Contains(flat, want) {
					t.Errorf("no %q in\n%s", want, got.Data)
				}
			}
		})
	}

	// Nothing tells one address of a list of them from another.
	const urls = "Steps:\n  - Send:\n      Apprise:\n        URL: http://apprise.invalid/\n        URLs: [tgram://one, tgram://two]\n"
	for list, asks := range map[string]bool{"[!kept '', !kept '']": false, "[!kept '']": true, "[!kept '', !kept '', tgram://new]": true} {
		zero := 0
		_, err := config.ApplyOps([]byte(urls), nil, nil, []config.Op{{Op: "setStepYAML", Index: &zero, YAML: "Send:\n  Apprise:\n    URL: http://apprise.invalid/\n    URLs: " + list + "\n"}}, t.TempDir())
		if (err != nil) != asks {
			t.Errorf("%s: %v", list, err)
		}
	}
}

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
