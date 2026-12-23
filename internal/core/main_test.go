package core_test

import (
	"fmt"
	"os"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

func TestMain(m *testing.M) {
	// The test program stands in for ant when FAKE_ANT is set (see fakeAnt).
	if token, ok := os.LookupEnv("FAKE_ANT"); ok {
		fmt.Println(token)
		os.Exit(0)
	}
	testutil.Main(m)
}
