package signin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"time"
)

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
	var f file
	data, err := os.ReadFile(m.Path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return fmt.Errorf("cannot read the token file: %w", cause(err))
	case json.Unmarshal(data, &f) != nil:
		return errors.New("the token file is damaged: delete it and sign in again")
	}
	write, changeErr := change(&f)
	if !write {
		return changeErr
	}
	if err := m.save(&f); err != nil {
		return errors.Join(changeErr, err)
	}
	return changeErr
}

// save writes the file. The lock is held.
func (m *Manager) save(f *file) error {
	data, err := json.MarshalIndent(f, "", "  ") //nolint:gosec // the private file is where the tokens belong
	if err != nil {
		return err
	}
	if err := m.Write(m.Path, data); err != nil {
		return fmt.Errorf("cannot write the token file: %w", cause(err))
	}
	return nil
}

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
