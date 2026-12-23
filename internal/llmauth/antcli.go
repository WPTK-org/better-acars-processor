package llmauth

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

// The sign-in of Anthropic's ant CLI, asked for by running it. Its files are not
// read here and its token is not refreshed here: ant does both.

const (
	antTimeout = 20 * time.Second
	// ant does not say how long its token lasts, so it is asked again soon.
	antKept = 2 * time.Minute
)

var antProfile = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// ValidAntProfile tells whether name can be passed to ant: it cannot be taken
// for a flag or a path.
func ValidAntProfile(name string) bool { return name == "" || antProfile.MatchString(name) }

// NewAntCLI gives the access token of ant's sign-in, of its active profile when
// profile is empty.
func NewAntCLI(profile string) *Cached {
	return NewCached(func(ctx context.Context) (string, time.Duration, error) {
		token, err := antToken(ctx, profile)
		return token, antKept, err
	})
}

// antPath is the ant program on PATH. A match in the working folder, or through
// a relative entry of PATH, is refused.
func antPath() (string, error) {
	path, err := exec.LookPath("ant")
	switch {
	case errors.Is(err, exec.ErrDot) || (err == nil && !filepath.IsAbs(path)):
		return "", errors.New("the ant found first is in the working folder or a relative folder of PATH, so it is not run")
	case err != nil:
		return "", errors.New("the ant CLI is not on PATH")
	// A batch file, as Apache Ant's is, would be run by a shell.
	case runtime.GOOS == "windows" && !strings.EqualFold(filepath.Ext(path), ".exe"):
		return "", errors.New("the ant found first on PATH is not Anthropic's ant.exe (Apache Ant has the same name)")
	}
	return path, nil
}

// capped keeps the first bytes written to it, and says whether there were more.
// The buffer is not embedded: its ReadFrom would go past Write.
type capped struct {
	kept bytes.Buffer
	over bool
}

func (c *capped) Write(p []byte) (int, error) {
	n := len(p)
	if room := maxTokenFile - c.kept.Len(); n > room {
		c.over, p = true, p[:room]
	}
	_, _ = c.kept.Write(p)
	return n, nil
}

// antToken runs ant. No error repeats what it wrote.
func antToken(ctx context.Context, profile string) (string, error) {
	if !ValidAntProfile(profile) {
		return "", errors.New("the ant profile name is not usable")
	}
	path, err := antPath()
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, antTimeout)
	defer cancel()
	args := []string{"auth", "print-credentials", "--access-token"}
	if profile != "" {
		args = append(args, "--profile", profile)
	}
	var out capped
	cmd := exec.CommandContext(ctx, path, args...) //nolint:gosec // a fixed name from PATH and a checked profile
	cmd.Stdout = &out
	// A program ant started may hold the output open after ant has ended.
	cmd.WaitDelay = time.Second
	err = cmd.Run()
	var exit *exec.ExitError
	switch {
	case ctx.Err() != nil:
		return "", errors.New("ant auth print-credentials did not finish in time")
	case errors.As(err, &exit):
		return "", fmt.Errorf("ant auth print-credentials failed with status %d: sign in with ant auth login", exit.ExitCode())
	case err != nil:
		return "", errors.New("ant auth print-credentials could not be run")
	}
	token := strings.TrimSpace(out.kept.String())
	if out.over || !usableToken(token) || strings.HasPrefix(token, "{") {
		return "", errors.New("ant auth print-credentials did not print one access token")
	}
	return token, nil
}
