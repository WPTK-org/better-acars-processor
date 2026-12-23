package app_test

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

// hangArg starts a child that does nothing and ignores its input: what a
// helper that does not answer looks like to the host.
const hangArg = "-replay-child-hang"

// The tests start the program's own helper, which is this binary, by the
// argument the program uses. It takes no environment variable: the helper has
// none of the host's.
func TestMain(m *testing.M) {
	if len(os.Args) == 2 {
		switch os.Args[1] {
		case app.ChildArg:
			os.Exit(app.RunReplayChild(os.Stdin, os.Stdout))
		case hangArg:
			time.Sleep(time.Hour)
			os.Exit(0)
		case "-replay-child-toolong":
			// A line longer than the host reads, and then nothing more.
			_, _ = os.Stdout.WriteString(strings.Repeat("x", 5<<20) + "\n")
			time.Sleep(time.Hour)
			os.Exit(0)
		case "-replay-child-nonsense":
			// What is not a line of the protocol.
			_, _ = os.Stdout.WriteString("this is not JSON\n")
			time.Sleep(time.Hour)
			os.Exit(0)
		}
	}
	testutil.Main(m)
}
