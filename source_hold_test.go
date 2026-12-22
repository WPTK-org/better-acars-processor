package main

import "testing"

func TestWaitForLongest(t *testing.T) {
	useConfig(t, Config{})
	newTestDB(t)
	config.ACARSProcessorSettings.ACARSHub.Intake.WaitForLongestSeconds = 1
	q := newMessageQueue(10)
	send := func(line string) { ingest("test", "", []byte(line), q, q.add) }

	send(`{"tail":"N999ZZ","label":"81","msgno":"M01A","text":"MADE UP"}`)
	send(`{"tail":"N999ZZ","label":"81","msgno":"M01A","text":"MADE UP MESSAGE"}`)
	send(`{"tail":"N999ZZ","label":"81","msgno":"M01A","text":"MADE"}`)
	if len(q.messages) != 0 {
		t.Fatalf("%d queued before the wait ended", len(q.messages))
	}
	if got := nextText(t, q.messages); got != "MADE UP MESSAGE" || len(q.messages) != 0 {
		t.Errorf("%q and %d more", got, len(q.messages))
	}

	// Another block, a status, or no message number: nothing to wait for.
	send(`{"tail":"N999ZZ","label":"81","msgno":"M01A","assstat":"complete","text":"WHOLE"}`)
	send(`{"tail":"N999ZZ","label":"81","text":"NO NUMBER"}`)
	if len(q.messages) != 2 {
		t.Fatalf("%d queued, want 2", len(q.messages))
	}
	<-q.messages
	<-q.messages

	// Stopping does not lose what is held.
	send(`{"tail":"N999ZZ","label":"81","msgno":"M02A","text":"HELD"}`)
	send(`{"tail":"N999ZZ","label":"81","msgno":"M02B","text":"ALSO HELD"}`)
	q.hold.flush()
	var rows int64
	if err := db.Model(&ACARSMessage{}).Where("message_text = ? OR message_text = ?", "HELD", "ALSO HELD").Count(&rows).Error; err != nil {
		t.Fatal(err)
	}
	if rows != 2 || len(q.messages) != 2 {
		t.Errorf("%d rows, %d queued", rows, len(q.messages))
	}
}
