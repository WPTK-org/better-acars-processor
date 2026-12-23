package llmauth_test

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/llmauth"
)

// The test program stands in for ant when copied under that name.
func TestMain(m *testing.M) {
	if reply, ok := os.LookupEnv("FAKE_ANT"); ok {
		switch reply {
		case "args":
			fmt.Println(strings.Join(os.Args[1:], ","))
		case "fail":
			fmt.Println("CANARY")
			fmt.Fprintln(os.Stderr, "CANARY")
			os.Exit(3)
		case "huge":
			fmt.Print(strings.Repeat("CANARY", 20000))
		default:
			fmt.Print(reply)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// fakeAnt puts a copy of the test program in dir under the name.
func fakeAnt(t *testing.T, dir, name string) {
	t.Helper()
	from, err := os.Open(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = from.Close() }()
	to, err := os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_WRONLY, 0o700) //nolint:gosec // a test's program
	if err != nil {
		t.Fatal(err)
	}
	_, err = io.Copy(to, from)
	if closeErr := to.Close(); err != nil || closeErr != nil {
		t.Fatal(err, closeErr)
	}
}

func antName() string {
	if runtime.GOOS == "windows" {
		return "ant.exe"
	}
	return "ant"
}

func TestAntCLI(t *testing.T) {
	dir := t.TempDir()
	fakeAnt(t, dir, antName())
	t.Setenv("PATH", dir)
	for name, tc := range map[string]struct{ reply, profile, token, err string }{
		"the token":     {"made-up-token\n", "", "made-up-token", ""},
		"the arguments": {"args", "", "auth,print-credentials,--access-token", ""},
		"a profile":     {"args", "work.2", "auth,print-credentials,--access-token,--profile,work.2", ""},
		"a failure":     {"fail", "", "", "status 3"},
		"too much":      {"huge", "", "", "one access token"},
		"nothing":       {"", "", "", "one access token"},
		"the JSON form": {`{"access_token":"CANARY"}`, "", "", "one access token"},
		"two lines":     {"CANARY\nCANARY", "", "", "one access token"},
		"a flag":        {"x", "--CANARY", "", "profile name"},
		"a path":        {"x", "../CANARY", "", "profile name"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("FAKE_ANT", tc.reply)
			token, err := llmauth.NewAntCLI(tc.profile).Token(context.Background())
			switch {
			case tc.err == "" && (err != nil || token != tc.token):
				t.Errorf("%q, %v", token, err)
			case tc.err != "" && (err == nil || !strings.Contains(err.Error(), tc.err) || strings.Contains(err.Error(), "CANARY")):
				t.Errorf("%q, %v", token, err)
			}
		})
	}
}

func TestAntCLIIsOnlyRunFromPATH(t *testing.T) {
	dir := t.TempDir()
	fakeAnt(t, dir, antName())
	t.Setenv("FAKE_ANT", "CANARY")
	check := func(path, want string) {
		t.Setenv("PATH", path)
		if _, err := llmauth.NewAntCLI("").Token(context.Background()); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("PATH %q: %v", path, err)
		}
	}
	check(t.TempDir(), "not on PATH")
	t.Chdir(dir)
	check(".", "relative")
	if runtime.GOOS == "windows" {
		t.Chdir(t.TempDir())
		batch := t.TempDir()
		if err := os.WriteFile(filepath.Join(batch, "ant.bat"), []byte("@echo CANARY\r\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		check(batch, "Apache Ant")
	}
}
