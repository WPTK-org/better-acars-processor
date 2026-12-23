package signin

import (
	"context"
	"errors"
	"io/fs"
	"os"
)

// SignedIn tells which providers a sign-in is kept for. It calls no service, so
// one the service has since ended still counts until it is next used. It makes
// no file where there is none.
func (m *Manager) SignedIn(ctx context.Context) (map[string]bool, error) {
	in := map[string]bool{}
	if _, err := os.Stat(m.Path); errors.Is(err, fs.ErrNotExist) {
		return in, nil
	}
	err := m.update(ctx, func(f *file) (bool, error) {
		for _, provider := range Providers {
			if a := *f.account(provider); a != nil && (a.Key != "" || a.RefreshToken != "") {
				in[provider] = true
			}
		}
		return false, nil
	})
	return in, err
}
