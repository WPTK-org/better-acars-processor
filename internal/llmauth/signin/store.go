package signin

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"
)

// How long a write of the token file is tried again. A virus scanner or another
// reader can make Windows refuse the rename for a moment.
const saveFor = 5 * time.Second

// file is what is kept. It holds secrets: nothing of it is logged or shown.
type file struct {
	// HostID names this installation to OpenAI. It is not a secret.
	HostID     string   `json:"host_id,omitempty"`
	OpenRouter *account `json:"openrouter,omitempty"`
	ChatGPT    *account `json:"chatgpt,omitempty"`
	Gemini     *account `json:"gemini,omitempty"`
}

type account struct {
	// openrouter's key, which does not expire unless the person set it to.
	Key          string    `json:"key,omitempty"`
	ClientID     string    `json:"client_id,omitempty"`
	Subject      string    `json:"subject,omitempty"`
	Email        string    `json:"email,omitempty"`
	AccessToken  string    `json:"access_token,omitempty"`
	RefreshToken string    `json:"refresh_token,omitempty"`
	Scope        string    `json:"scope,omitempty"`
	Expiry       time.Time `json:"expiry,omitzero"`
}

func (f *file) account(provider string) **account {
	switch provider {
	case OpenRouter:
		return &f.OpenRouter
	case ChatGPT:
		return &f.ChatGPT
	}
	return &f.Gemini
}

// update reads the file, lets change alter it and writes it back if change says
// so, with every other use of the file held off, by this program or another.
func (m *Manager) update(ctx context.Context, change func(*file) (write bool, err error)) error {
	if m.Path == "" {
		return errors.New("there is no place for the token file")
	}
	unlock, err := lockFile(ctx, m.Path+".lock")
	if err != nil {
		return fmt.Errorf("cannot lock the token file (is the config's folder writable?): %w", cause(err))
	}
	defer unlock()
	if m.Restrict != nil {
		// The lock holds nothing, so a volume without access lists is no matter.
		if _, done := restricted.LoadOrStore(m.Path, true); !done {
			_ = m.Restrict(m.Path + ".lock")
		}
	}
	var f file
	data, err := readPrivate(m.Path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return fmt.Errorf("cannot read the token file: %w", cause(err))
	case json.Unmarshal(data, &f) != nil:
		return errors.New("the token file is damaged: delete it and sign in again")
	}
	m.restoreUnsaved(&f)
	write, changeErr := change(&f)
	if !write {
		// Another try at what could not be written before.
		if m.hasUnsaved() {
			_ = m.write(&f)
		}
		return changeErr
	}
	if err := m.save(&f); err != nil {
		return errors.Join(changeErr, err)
	}
	return changeErr
}

// The lock files restricted by this program.
var restricted sync.Map

// save writes the file, trying again for a while. The lock is held.
func (m *Manager) save(f *file) error {
	deadline := time.Now().Add(cmp.Or(m.SaveRetry, saveFor))
	for wait := 20 * time.Millisecond; ; wait = min(2*wait, 500*time.Millisecond) {
		err := m.write(f)
		if err == nil || time.Until(deadline) < wait {
			return err
		}
		time.Sleep(wait)
	}
}

// write writes the file once. The lock is held.
func (m *Manager) write(f *file) error {
	data, err := json.MarshalIndent(f, "", "  ") //nolint:gosec // the private file is where the tokens belong
	if err != nil {
		return err
	}
	if err := m.Write(m.Path, data); err != nil {
		return fmt.Errorf("cannot write the token file: %w", cause(err))
	}
	syncDir(filepath.Dir(m.Path))
	// f holds whatever was waiting to be written.
	unsaved.Lock()
	defer unsaved.Unlock()
	for _, provider := range Providers {
		delete(unsaved.m, unsavedKey{m.Path, provider})
	}
	return nil
}

// Renewed tokens that could not be written. The old refresh token is spent, so
// they are all that is left of the sign-in. They are kept for the life of the
// program.
var unsaved = struct {
	sync.Mutex
	m map[unsavedKey]unsavedAccount
}{m: map[unsavedKey]unsavedAccount{}}

type unsavedKey struct{ path, provider string }

type unsavedAccount struct {
	// The refresh token the file still holds.
	spent string
	account
}

func (m *Manager) keepUnsaved(provider, spent string, a account) {
	unsaved.Lock()
	defer unsaved.Unlock()
	unsaved.m[unsavedKey{m.Path, provider}] = unsavedAccount{spent, a}
}

// restoreUnsaved puts them in place of what the file holds, unless the file has
// moved on: a sign-out or a new sign-in counts.
func (m *Manager) restoreUnsaved(f *file) {
	unsaved.Lock()
	defer unsaved.Unlock()
	for _, provider := range Providers {
		key := unsavedKey{m.Path, provider}
		kept, ok := unsaved.m[key]
		if !ok {
			continue
		}
		if slot := f.account(provider); *slot != nil && (*slot).RefreshToken == kept.spent {
			a := kept.account
			*slot = &a
		} else {
			delete(unsaved.m, key)
		}
	}
}

func (m *Manager) isUnsaved(provider string) bool {
	unsaved.Lock()
	defer unsaved.Unlock()
	_, ok := unsaved.m[unsavedKey{m.Path, provider}]
	return ok
}

func (m *Manager) hasUnsaved() bool { return slices.ContainsFunc(Providers, m.isUnsaved) }

// cause is an error of the file system without its path.
func cause(err error) error {
	var path *fs.PathError
	if errors.As(err, &path) {
		return path.Err
	}
	var link *os.LinkError
	if errors.As(err, &link) {
		return link.Err
	}
	return err
}

// keep saves the account of a new sign-in.
func (m *Manager) keep(ctx context.Context, provider string, a account) error {
	return m.update(ctx, func(f *file) (bool, error) {
		*f.account(provider) = &a
		return true, nil
	})
}
