package app_test

import (
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/filters"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
	"gorm.io/gorm"
)

func TestDatabaseKeepsACARSMessage(t *testing.T) {
	testutil.NewTestDB(t)
	want := testutil.DecodeACARS(t, `{"timestamp":1760000000.5,"station_id":"TEST-STATION","channel":1,"freq":131.55,
		"level":-12.5,"error":1,"mode":"2","label":"H1","block_id":"3","tail":"N00001","flight":"XX0001",
		"msgno":"M01A","text":"MADE UP MESSAGE","assstat":"made up",
		"app":{"name":"decoder","ver":"1","proxied":true,"proxied_by":"router"}}`)
	m := want
	if err := core.DB.Create(&m).Error; err != nil {
		t.Fatal(err)
	}
	var got core.ACARSMessage
	if err := core.DB.First(&got, m.ID).Error; err != nil {
		t.Fatal(err)
	}
	got.Model = gorm.Model{}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("read back\n%+v\nwant\n%+v", got, want)
	}
}

func TestDatabaseKeepsVDLM2Message(t *testing.T) {
	testutil.NewTestDB(t)
	want := testutil.DecodeVDLM2(t, `{"vdl2":{"app":{"name":"decoder","ver":"1"},"avlc":{"cr":"Command",
		"src":{"addr":"ABC001","type":"Aircraft"},"dst":{"addr":"DEF002","type":"Ground station"},
		"frame_type":"I","rseq":1,"sseq":2,"poll":true,
		"acars":{"crc_ok":true,"more":true,"reg":"N00001","mode":"2","label":"H1","blk_id":"3",
		"flight":"XX0001","msg_num":"M01","msg_num_seq":"A","msg_text":"MADE UP MESSAGE"}},
		"burst_len_octets":40,"freq":136975000,"idx":1,"freq_skew":1.25,"noise_level":-48.5,
		"sig_level":-21.5,"station":"TEST-STATION","t":{"sec":1760000000,"usec":250000}}}`)
	m := want
	if err := core.DB.Create(&m).Error; err != nil {
		t.Fatal(err)
	}
	var got core.VDLM2Message
	if err := core.DB.First(&got, m.ID).Error; err != nil {
		t.Fatal(err)
	}
	got.Model = gorm.Model{}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("read back\n%+v\nwant\n%+v", got, want)
	}
}

// MySQL 8 takes no date of all zeroes with its default settings, which is what an
// unset time.Time is written as.
func TestAWaitingMessageHasNoProcessingTimes(t *testing.T) {
	testutil.NewTestDB(t)
	acars, vdlm2 := testutil.DecodeACARS(t, `{"label":"H1","text":"MADE UP"}`), testutil.DecodeVDLM2(t, `{"vdl2":{}}`)
	for _, message := range []core.Message{&acars, &vdlm2} {
		if err := core.DB.Create(message).Error; err != nil {
			t.Fatal(err)
		}
		var unset int64
		if err := core.DB.Model(message).Where("processing_started_at IS NULL AND processing_finished_at IS NULL").Count(&unset).Error; err != nil {
			t.Fatal(err)
		}
		if unset != 1 {
			t.Errorf("%T: %d rows with neither time, want 1", message, unset)
		}
	}
}

func TestDatabaseIndexesProcessed(t *testing.T) {
	testutil.NewTestDB(t)
	for _, model := range []any{core.ACARSMessage{}, core.VDLM2Message{}} {
		if !core.DB.Migrator().HasIndex(model, "Processed") {
			t.Errorf("%T has no index on Processed", model)
		}
	}
}

// Several workers share the one connection. All queued messages must get
// marked processed without anything waiting on itself.
func TestDatabaseWorkersShareOneConnection(t *testing.T) {
	c := config.Active
	c.ACARSProcessorSettings.ACARSHub.MaxConcurrentRequests = 4
	// Each message queries the database twice for similar messages.
	// shortcut: MaximumLookBehind stays unset because setting it writes a
	// global from every worker (B8); set it once that is fixed.
	filter := filters.BuiltinFilter{}
	filter.PreviousMessageSimilarity.Similarity = 1
	c.Steps = []config.ProcessingStep{{Filter: filters.FilterStep{Builtin: filter}}}
	testutil.UseConfig(t, c)
	testutil.NewTestDB(t)

	const each = 25
	queue := make(chan core.APMessageQeueueItem, 2*each)
	for i := range each {
		a := core.ACARSMessage{MessageText: fmt.Sprintf("acars %d", i)}
		v := core.VDLM2Message{}
		v.VDL2.AVLC.ACARS.MessageText = fmt.Sprintf("vdlm2 %d", i)
		if err := core.DB.Create(&a).Error; err != nil {
			t.Fatal(err)
		}
		if err := core.DB.Create(&v).Error; err != nil {
			t.Fatal(err)
		}
		queue <- core.APMessageQeueueItem{Message: &a, SavedIn: core.OpenedDatabase(), APMessage: a.Prepare()}
		queue <- core.APMessageQeueueItem{Message: &v, SavedIn: core.OpenedDatabase(), APMessage: v.Prepare()}
	}
	runWorkers(t, queue, app.NewPipeline(config.Active.Steps, core.NewStore()).Process)

	done := make(chan struct{})
	go func() {
		defer close(done)
		for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			var a, v int64
			core.DB.Model(&core.ACARSMessage{}).Where("processed = ?", true).Count(&a)
			core.DB.Model(&core.VDLM2Message{}).Where("processed = ?", true).Count(&v)
			if a == each && v == each {
				return
			}
		}
		t.Error("not every message was marked processed")
	}()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("deadlock on the database connection")
	}
}

func TestSimilarityFilterUsesProcessedMessages(t *testing.T) {
	testutil.NewTestDB(t)

	processedACARS := core.ACARSMessage{Processed: true, MessageText: "PROCESSED ACARS TEXT"}
	processedVDLM2 := core.VDLM2Message{Processed: true}
	processedVDLM2.VDL2.AVLC.ACARS.MessageText = "ANOTHER ONE FROM VDL"
	unprocessed := core.ACARSMessage{MessageText: "0123456789 9876543210"}
	for _, row := range []any{&processedACARS, &processedVDLM2, &unprocessed} {
		if err := core.DB.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}

	f := filters.BuiltinFilter{}
	f.PreviousMessageSimilarity.Similarity = 0.9

	for text, want := range map[string]bool{
		"PROCESSED ACARS TEXT":    true,
		"ANOTHER ONE FROM VDL":    true,
		"0123456789 9876543210":   false,
		"nothing like the others": false,
	} {
		got, reason, err := f.Filter(nil, core.APMessage{core.ACARSProcessorPrefix + "MessageText": text})
		if err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Errorf("%q filtered = %t (%s), want %t", text, got, reason, want)
		}
	}
}
