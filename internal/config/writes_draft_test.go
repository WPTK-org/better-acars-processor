package config

import (
	"errors"
	"testing"
)

// A file that a person confirmed with the password stays confirmed in the draft:
// a later request that leaves it as it is is no news, one that adds or changes a
// target is judged as ever.
func TestConfirmedFileStaysConfirmedInItsDraft(t *testing.T) {
	dir, _ := ownLayout(t)
	existingFile(t, dir, "credentials.txt")
	existingFile(t, dir, "other.txt")
	existingFile(t, dir, "third.txt")
	path := []any{"Steps", 0, "Send", "JSONLines", "Path"}
	running := configWith(t, path, "beside.txt")
	set := func(draft *Edit, p []any, value string, confirmed bool) (*Edit, error) {
		var data []byte
		var table *StepTable
		if draft != nil {
			data, table = draft.Data, draft.Table
		}
		return ApplyOpsConfirmed(running, data, table, []Op{{Op: "set", Path: p, Value: value}}, dir, confirmed)
	}
	var exists *ExistsError
	draft, err := set(nil, path, "credentials.txt", true)
	if err != nil {
		t.Fatal(err)
	}

	// An unrelated edit after the confirmed file passes without the password.
	other := []any{"Steps", 0, "Send", "JSONLines", "Delay"}
	if _, err := set(draft, other, "5m", false); errors.As(err, &exists) {
		t.Errorf("an unrelated edit after a confirmed file: %v", err)
	}
	// The setting set again to the same file is no news.
	if _, err := set(draft, path, "credentials.txt", false); err != nil {
		t.Errorf("the confirmed file set again: %v", err)
	}
	// Changing the confirmed setting to a third existing file needs the password.
	if _, err := set(draft, path, "third.txt", false); !errors.As(err, &exists) {
		t.Errorf("a third existing file: %v", err)
	}
	if _, err := set(draft, path, "third.txt", true); err != nil {
		t.Errorf("a third existing file with the password: %v", err)
	}
	// A second existing file in another step needs it.
	two := ops2(`{"op":"insertStep","index":1,"step":{"Send":{"JSONLines":{"Path":"other.txt"}}}}`)
	if _, err := ApplyOpsConfirmed(running, draft.Data, draft.Table, two, dir, false); !errors.As(err, &exists) {
		t.Errorf("a second existing file: %v", err)
	}
	// A draft thrown away forgets the confirmed file.
	if _, err := set(nil, other, "5m", false); err != nil {
		t.Fatal(err)
	}
	if _, err := set(nil, path, "credentials.txt", false); !errors.As(err, &exists) {
		t.Errorf("after the draft was thrown away: %v", err)
	}
	// A draft the owner made by hand counts.
	hand := configWith(t, path, "credentials.txt")
	if _, err := ApplyOpsConfirmed(running, hand, nil, []Op{{Op: "set", Path: other, Value: "5m"}}, dir, false); errors.As(err, &exists) {
		t.Errorf("a hand-made draft: %v", err)
	}
}
