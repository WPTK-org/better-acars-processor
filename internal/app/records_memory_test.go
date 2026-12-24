package app

import (
	"runtime"
	"testing"
	"time"
	"weak"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
)

// A record that leaves a ring is gone, not held on to by the array under it.
func TestRecordsLetGoOfOldOnes(t *testing.T) {
	for ring, state := range map[string]string{"recent": core.ResultSent, "attention": core.ResultFailed} {
		t.Run(ring, func(t *testing.T) {
			s := NewRecordStore(time.Now())
			add := func() {
				trace := core.NewTrace()
				trace.Begin(core.TraceHead{Text: "MADE UP"}, []core.TraceRow{{StepID: "s1", Kind: core.KindSend, Result: state}})
				trace.EndProcess(0, false)
				s.Update(trace, 1)
			}
			add()
			first := weak.Make(s.recent[0])
			// One that falls out of both rings.
			for range recentRecords {
				add()
			}
			runtime.GC()
			if first.Value() != nil {
				t.Error("the first record is still in memory")
			}
			runtime.KeepAlive(s)
		})
	}
}
