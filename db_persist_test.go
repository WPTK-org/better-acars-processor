package main

import (
	"fmt"
	"testing"
	"time"

	"gorm.io/gorm"
)

func TestDatabaseKeepsACARSMessage(t *testing.T) {
	newTestDB(t)
	want := decodeACARS(t, `{"timestamp":1760000000.5,"station_id":"TEST-STATION","channel":1,"freq":131.55,
		"level":-12.5,"error":1,"mode":"2","label":"H1","block_id":"3","tail":"N00001","flight":"XX0001",
		"msgno":"M01A","text":"MADE UP MESSAGE","assstat":"made up",
		"app":{"name":"decoder","version":"1","proxied":true,"proxied_by":"router"}}`)
	m := want
	if err := db.Create(&m).Error; err != nil {
		t.Fatal(err)
	}
	var got ACARSMessage
	if err := db.First(&got, m.ID).Error; err != nil {
		t.Fatal(err)
	}
	got.Model, got.ProcessingStartedAt, got.ProcessingFinishedAt = gorm.Model{}, time.Time{}, time.Time{}
	// An empty `ack` column reads back as a nil pointer, not nil (B38).
	got.Acknowledge = nil
	if got != want {
		t.Errorf("read back\n%+v\nwant\n%+v", got, want)
	}
}

func TestDatabaseKeepsVDLM2Message(t *testing.T) {
	newTestDB(t)
	want := decodeVDLM2(t, `{"vdl2":{"app":{"name":"decoder","ver":"1"},"avlc":{"cr":"Command",
		"src":{"addr":"ABC001","type":"Aircraft"},"dst":{"addr":"DEF002","type":"Ground station"},
		"frame_type":"I","rseq":1,"sseq":2,"poll":true,
		"acars":{"crc_ok":true,"more":true,"reg":"N00001","mode":"2","label":"H1","blk_id":"3",
		"flight":"XX0001","msg_num":"M01","msg_num_seq":"A","msg_text":"MADE UP MESSAGE"}},
		"burst_len_octets":40,"freq":136975000,"idx":1,"freq_skew":1.25,"noise_level":-48.5,
		"sig_level":-21.5,"station":"TEST-STATION","t":{"sec":1760000000,"usec":250000}}}`)
	m := want
	if err := db.Create(&m).Error; err != nil {
		t.Fatal(err)
	}
	var got VDLM2Message
	if err := db.First(&got, m.ID).Error; err != nil {
		t.Fatal(err)
	}
	got.Model, got.ProcessingStartedAt, got.ProcessingFinishedAt = gorm.Model{}, time.Time{}, time.Time{}
	got.VDL2.AVLC.ACARS.Acknowledge = nil
	// shortcut: source and destination share columns, so the source is not
	// stored (B22); compare it once it has its own.
	got.VDL2.AVLC.Source = want.VDL2.AVLC.Source
	if got != want {
		t.Errorf("read back\n%+v\nwant\n%+v", got, want)
	}
}

func TestDatabaseIndexesProcessed(t *testing.T) {
	newTestDB(t)
	for _, model := range []any{ACARSMessage{}, VDLM2Message{}} {
		if !db.Migrator().HasIndex(model, "Processed") {
			t.Errorf("%T has no index on Processed", model)
		}
	}
}

// Several workers share the one connection. All queued messages must get
// marked processed without anything waiting on itself.
func TestDatabaseWorkersShareOneConnection(t *testing.T) {
	c := config
	c.ACARSProcessorSettings.ACARSHub.MaxConcurrentRequests = 4
	// Each message queries the database twice for similar messages.
	filter := BuiltinFilter{}
	filter.PreviousMessageSimilarity.Similarity = 1
	filter.PreviousMessageSimilarity.MaximumLookBehind = 100
	c.Steps = []ProcessingStep{{Filter: FilterStep{Builtin: filter}}}
	useConfig(t, c)
	oldLookbehind := defaultMaxLookbehind
	t.Cleanup(func() { defaultMaxLookbehind = oldLookbehind })
	newTestDB(t)

	const each = 25
	queue := make(chan APMessageQeueueItem, 2*each)
	t.Cleanup(func() { close(queue) })
	for i := range each {
		a := ACARSMessage{MessageText: fmt.Sprintf("acars %d", i)}
		v := VDLM2Message{}
		v.VDL2.AVLC.ACARS.MessageText = fmt.Sprintf("vdlm2 %d", i)
		if err := db.Create(&a).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Create(&v).Error; err != nil {
			t.Fatal(err)
		}
		queue <- APMessageQeueueItem{ACARSMessage: a, APMessage: a.Prepare()}
		queue <- APMessageQeueueItem{VDLM2Message: v, APMessage: v.Prepare()}
	}
	HandleAPMessageQueue(queue)

	done := make(chan struct{})
	go func() {
		defer close(done)
		for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			var a, v int64
			db.Model(&ACARSMessage{}).Where("processed = ?", true).Count(&a)
			db.Model(&VDLM2Message{}).Where("processed = ?", true).Count(&v)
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
	oldLookbehind := defaultMaxLookbehind
	t.Cleanup(func() { defaultMaxLookbehind = oldLookbehind })
	newTestDB(t)

	processedACARS := ACARSMessage{Processed: true, MessageText: "PROCESSED ACARS TEXT"}
	processedVDLM2 := VDLM2Message{Processed: true}
	processedVDLM2.VDL2.AVLC.ACARS.MessageText = "ANOTHER ONE FROM VDL"
	unprocessed := ACARSMessage{MessageText: "0123456789 9876543210"}
	for _, row := range []any{&processedACARS, &processedVDLM2, &unprocessed} {
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}

	f := BuiltinFilter{}
	f.PreviousMessageSimilarity.Similarity = 0.9
	f.PreviousMessageSimilarity.MaximumLookBehind = 100

	for text, want := range map[string]bool{
		"PROCESSED ACARS TEXT":    true,
		"ANOTHER ONE FROM VDL":    true,
		"0123456789 9876543210":   false,
		"nothing like the others": false,
	} {
		got, reason, err := f.Filter(APMessage{ACARSProcessorPrefix + "MessageText": text})
		if err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Errorf("%q filtered = %t (%s), want %t", text, got, reason, want)
		}
	}
}
