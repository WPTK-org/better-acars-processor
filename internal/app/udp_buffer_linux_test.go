package app_test

import (
	"context"
	"net"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

// The system gives less than it is asked for without an error.
func TestASmallReceiveBufferIsWarnedAbout(t *testing.T) {
	testutil.ResetStats(t)
	content, err := os.ReadFile("/proc/sys/net/core/rmem_max")
	if err != nil {
		t.Skip(err)
	}
	most, err := strconv.Atoi(strings.TrimSpace(string(content)))
	if err != nil {
		t.Fatal(err)
	}
	conn, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	logs := captureLog(t)
	ctx, stop := context.WithCancel(context.Background())
	served := make(chan struct{})
	go func() {
		defer close(served)
		_, _ = app.ServeDatagrams(ctx, "made up", conn, func([]byte) {})
	}()
	waitFor(t, "listening", func() bool { return logs.Count("listening for") == 1 })
	stop()
	<-served
	want := 0
	if most < 4<<20 {
		want = 1
	}
	if got := logs.Count("net.core.rmem_max"); got != want {
		t.Errorf("%d warnings with net.core.rmem_max at %d, want %d: %q", got, most, want, logs.messages)
	}
}
