package app_test

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

// hangArg starts a child that does nothing and ignores its input: what a
// helper that does not answer looks like to the host.
const hangArg = "-replay-child-hang"

// pendingArg starts a child that says on its standard error the most lines it
// held unsettled.
const pendingArg = "-replay-child-pending"

// saysArg starts a child that says its second argument, whatever it is sent.
const saysArg = "-replay-child-says"

// seenArg starts a child that says it is done with as many lines as its second
// argument, before it was sent any, and then nothing more.
const seenArg = "-replay-child-seen"

// The tests start the program's own helper, which is this binary, by the
// argument the program uses. It takes no environment variable: the helper has
// none of the host's.
func TestMain(m *testing.M) {
	if len(os.Args) == 3 {
		switch os.Args[1] {
		case saysArg:
			_, _ = os.Stdout.WriteString(os.Args[2])
			_, _ = io.Copy(io.Discard, os.Stdin)
			os.Exit(0)
		case seenArg:
			n, _ := strconv.Atoi(os.Args[2])
			out := bufio.NewWriter(os.Stdout)
			for seq := range n {
				_, _ = fmt.Fprintf(out, `{"seen":%d}`+"\n", seq+1)
			}
			_ = out.Flush()
			time.Sleep(time.Hour)
			os.Exit(0)
		}
	}
	if len(os.Args) == 2 {
		switch os.Args[1] {
		case app.ChildArg:
			os.Exit(app.RunReplayChild(os.Stdin, os.Stdout))
		case pendingArg:
			most := 0
			app.SetUnsettledHook(func(n int) { most = max(most, n) })
			code := app.RunReplayChild(os.Stdin, os.Stdout)
			_, _ = fmt.Fprintf(os.Stderr, "unsettled=%d\n", most)
			os.Exit(code)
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
