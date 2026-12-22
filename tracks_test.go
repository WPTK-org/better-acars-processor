package main

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

func trackDB(t *testing.T) {
	t.Helper()
	useConfig(t, Config{ACARSProcessorSettings: ACARSProcessorSettings{HTTPServer: HTTPServerConfig{Address: "127.0.0.1:0", Tracks: true}}})
	openDB(t, "")
	if err := migrate(); err != nil {
		t.Fatal(err)
	}
}

// fix is a made-up message with a position, received seconds after a start.
func fix(tail string, seconds int, latitude, longitude float64) APMessage {
	m := at(tail, latitude, longitude)
	m[ACARSProcessorPrefix+"UnixTimestampMs"] = time.Date(2026, 1, 1, 0, 0, seconds, 0, time.UTC).UnixMilli()
	return m
}

func getTrack(t *testing.T, path string) (int, map[string]any) {
	t.Helper()
	w := httptest.NewRecorder()
	httpHandler(&messageFeed{}, func() int { return 0 }, false).ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
	var body map[string]any
	if w.Code == http.StatusOK {
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
	}
	return w.Code, body
}

// legs are the coordinates of each feature of a track, as [longitude latitude].
func legs(t *testing.T, track map[string]any) (got [][][]float64) {
	t.Helper()
	for _, feature := range track["features"].([]any) {
		geometry := feature.(map[string]any)["geometry"].(map[string]any)
		data, _ := json.Marshal(geometry["coordinates"])
		var line [][]float64
		if geometry["type"] == "Point" {
			var point []float64
			if err := json.Unmarshal(data, &point); err != nil {
				t.Fatal(err)
			}
			line = [][]float64{point}
		} else if err := json.Unmarshal(data, &line); err != nil {
			t.Fatal(err)
		}
		got = append(got, line)
	}
	return got
}

func TestTracks(t *testing.T) {
	trackDB(t)
	uplink := fix("N00001", 100, 10, 10)
	uplink[ACARSProcessorPrefix+"From"] = fromTower
	for _, m := range []APMessage{
		// A first position far from the rest.
		fix("N00001", 0, -30, 20),
		fix("N00001", 120, 40.1, -75),
		fix("N00001", 60, 40, -75), // late, but sorted by its time
		// A degree in a minute is 3600 knots.
		fix("N00001", 180, 41.1, -75),
		fix("N00001", 240, 40.2, -75),
		fix("N00001", 240, 40.2, -75),
		uplink,
		message("", "N00001", "H1", "", "no position"),
		// Another leg, two hours on.
		fix("N00001", 7500, 45, -70),
		fix("N00002", 0, 1, 2),
	} {
		recordPosition(sightingOf(m))
	}
	code, track := getTrack(t, "/api/tracks/n00001")
	want := [][][]float64{{{-75, 40}, {-75, 40.1}, {-75, 40.2}}, {{-70, 45}}}
	if got := legs(t, track); code != 200 || !slices.EqualFunc(got, want, func(a, b [][]float64) bool { return slices.EqualFunc(a, b, slices.Equal[[]float64]) }) {
		t.Errorf("%d %v, want %v", code, got, want)
	}
	if code, _ := getTrack(t, "/api/tracks/N99999"); code != 404 {
		t.Error("unknown aircraft:", code)
	}
	w := httptest.NewRecorder()
	httpHandler(&messageFeed{}, func() int { return 0 }, false).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/tracks", nil))
	var list []trackSummary
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil || len(list) != 2 || list[0].Aircraft != "N00001" || list[0].Positions != 6 {
		t.Errorf("%v %s", err, w.Body)
	}
}

func TestTracksAreOffAndPruned(t *testing.T) {
	trackDB(t)
	old := fix("N00001", 0, 1, 2)
	recordPosition(sightingOf(old))
	fresh := at("N00002", 1, 2)
	recordPosition(sightingOf(fresh))
	config.ACARSProcessorSettings.Database.RetentionDays = 1
	if err := pruneDatabase(context.Background()); err != nil {
		t.Fatal(err)
	}
	var left []string
	db.Model(&TrackPoint{}).Pluck("aircraft", &left)
	if !slices.Equal(left, []string{"N00002"}) {
		t.Error("left:", left)
	}
	config.ACARSProcessorSettings.HTTPServer.Tracks = false
	if code, _ := getTrack(t, "/api/tracks"); code != 404 {
		t.Error("tracks off:", code)
	}
}

func TestCheckTracks(t *testing.T) {
	err := checkSettings(ACARSProcessorSettings{HTTPServer: HTTPServerConfig{Tracks: true}})
	if err == nil {
		t.Error("Tracks without an Address was accepted")
	}
}

// An annotator's altitude goes with its position.
func TestTrackADSBAltitude(t *testing.T) {
	trackDB(t)
	m := MergeAPMessages(message("", "N00001", "H1", "", ""), FormatAsAPMessage(struct {
		A altitude `ap:"AircraftBarometerAltitudeFeet"`
	}{35000}, "Made"))
	m[ACARSProcessorPrefix+"AircraftLatitude"], m[ACARSProcessorPrefix+"AircraftLongitude"] = 40.0, -75.0
	recordPosition(sightingOf(m))
	var fix TrackPoint
	if err := db.First(&fix).Error; err != nil || fix.Source != "ADS-B" || fix.AltitudeFeet == nil || *fix.AltitudeFeet != 35000 {
		t.Errorf("%v %+v", err, fix)
	}
}

// Tracks and the geofence go by where the message says its aircraft is, also
// when SelectedFields leaves that out of what is sent on.
func TestPositionWithoutSelectedFields(t *testing.T) {
	trackDB(t)
	if err := db.AutoMigrate(ACARSMessage{}); err != nil {
		t.Fatal(err)
	}
	only := []string{"ACARSProcessor.MessageText"}
	config.ACARSProcessorSettings.ACARSHub.ACARS.SelectedFields = only
	p := newPipeline([]ProcessingStep{
		{Filter: FilterStep{SelectedFields: only}},
		{Filter: FilterStep{Geofence: geofence(zoneInside, GeofenceZone{Name: "far", Center: "0,10", RadiusNm: 1})}},
	}, newStore())
	p.tracks, p.feed = true, &messageFeed{}
	q := newMessageQueue(10)
	send := func(block string) {
		ingest("test", "", []byte(`{"tail":"N999ZZ","block_id":"`+block+`","label":"80","timestamp":1800000000,"text":"3N01 POSRPT 0001/01 KAAA/KBBB .N999ZZ/POS N 31.500W 82.250/FOB 39"}`), q, q.add)
		p.process(<-q.messages)
	}
	send("1")
	if last := string(p.feed.recent[0]); !strings.Contains(last, `"outcome":"filtered"`) {
		t.Errorf("the geofence did not see the position: %s", last)
	}
	var points []TrackPoint
	if err := db.Find(&points).Error; err != nil || len(points) != 1 || points[0].Aircraft != "N999ZZ" || points[0].Latitude != 31.5 {
		t.Errorf("%v: %+v", err, points)
	}
	// From a ground station, the same text is no position.
	send("A")
	if last := string(p.feed.recent[1]); !strings.Contains(last, `"outcome":"finished"`) {
		t.Errorf("a ground station's position was fenced: %s", last)
	}
}

// What a ground station says is not where the aircraft is. What ADS-B says of
// the aircraft is, whoever sent the message.
func TestUplinkPositions(t *testing.T) {
	trackDB(t)
	uplink := func(tail string) APMessage {
		m := fix(tail, 0, 40, -75)
		m[ACARSProcessorPrefix+"From"] = fromTower
		return m
	}
	far := GeofenceZone{Name: "annotated", Center: "10,10", RadiusNm: 10}
	for _, mode := range []string{zoneInside, zoneEnter} {
		f := geofence(mode, testCircle)
		f.FilterOnFailure = true
		if filtered, reason, _ := f.Filter(nil, uplink("N00001")); !filtered || reason != "no position" {
			t.Errorf("%s: %v %q", mode, filtered, reason)
		}
	}
	m := uplink("N00002")
	m[ACARSProcessorPrefix+"AircraftLatitude"], m[ACARSProcessorPrefix+"AircraftLongitude"] = 10.0, 10.0
	m[ACARSProcessorPrefix+"UnixTimestampMs"] = time.Now().UnixMilli()
	if filtered, reason, _ := geofence(zoneInside, far).Filter(nil, m); filtered {
		t.Error("the annotator's position was not used:", reason)
	}
	recordPosition(sightingOf(uplink("N00001")))
	recordPosition(sightingOf(m))
	var points []TrackPoint
	if err := db.Find(&points).Error; err != nil || len(points) != 1 || points[0].Source != "ADS-B" || points[0].Latitude != 10 {
		t.Errorf("%v %+v", err, points)
	}
}

// An annotator says where an aircraft is now, which for an old message is not
// where it was said from; and a message tried again is kept once.
func TestTrackOldAndRepeated(t *testing.T) {
	trackDB(t)
	adsb := func(tail string, age time.Duration, latitude float64) APMessage {
		return APMessage{ACARSProcessorPrefix + "TailCode": tail, ACARSProcessorPrefix + "UnixTimestampMs": time.Now().Add(-age).UnixMilli(),
			ACARSProcessorPrefix + "AircraftLatitude": latitude, ACARSProcessorPrefix + "AircraftLongitude": 10.0}
	}
	recordPosition(sightingOf(adsb("N00001", time.Hour, 10)))
	recent := adsb("N00002", time.Minute, 10)
	recordPosition(sightingOf(recent))
	recent[ACARSProcessorPrefix+"AircraftLatitude"] = 10.1
	recordPosition(sightingOf(recent))
	// The message's own position holds however old it is.
	recordPosition(sightingOf(fix("N00003", 0, 1, 2)))
	recordPosition(sightingOf(fix("N00003", 0, 1, 2)))
	var got []string
	db.Model(&TrackPoint{}).Order("aircraft").Pluck("aircraft", &got)
	if !slices.Equal(got, []string{"N00002", "N00003"}) {
		t.Error("kept:", got)
	}
}

// A line across the antimeridian is cut there, as GeoJSON has it.
func TestTrackAntimeridian(t *testing.T) {
	trackDB(t)
	recordPosition(sightingOf(fix("N00001", 0, 10, 179.9)))
	recordPosition(sightingOf(fix("N00001", 120, 10.2, -179.9)))
	_, track := getTrack(t, "/api/tracks/N00001")
	want := [][][]float64{{{179.9, 10}, {180, 10.1}}, {{-180, 10.1}, {-179.9, 10.2}}}
	got := legs(t, track)
	near := func(a, b []float64) bool { return math.Abs(a[0]-b[0]) < 1e-6 && math.Abs(a[1]-b[1]) < 1e-6 }
	if !slices.EqualFunc(got, want, func(a, b [][]float64) bool { return slices.EqualFunc(a, b, near) }) {
		t.Errorf("%v, want %v", got, want)
	}
}

// Anyone who reaches the server can ask for tracks, so each request reads a
// bounded number of rows, through an index.
func TestTrackQueriesAreBounded(t *testing.T) {
	trackDB(t)
	points := make([]TrackPoint, trackListPoints+10)
	for i := range points {
		points[i] = TrackPoint{Aircraft: "N00002", At: int64(1000 + i)}
	}
	points[0].Aircraft = "N00001"
	if err := db.CreateInBatches(points, 500).Error; err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	httpHandler(&messageFeed{}, func() int { return 0 }, false).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/tracks", nil))
	var list []trackSummary
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil || len(list) != 1 || list[0].Positions != trackListPoints {
		t.Errorf("%v %s", err, w.Body)
	}
	for _, column := range []string{"aircraft", "icao"} {
		var plan []struct{ Detail string }
		if err := db.Raw("EXPLAIN QUERY PLAN SELECT * FROM track_points WHERE " + column + " = 'x' ORDER BY at DESC, id DESC LIMIT 10").Scan(&plan).Error; err != nil {
			t.Fatal(err)
		}
		if len(plan) != 1 || !strings.Contains(plan[0].Detail, "USING INDEX") {
			t.Errorf("%s: %+v", column, plan)
		}
	}
}

// Positions kept by an earlier run are pruned also once Tracks is off.
func TestTracksPrunedWhenOff(t *testing.T) {
	trackDB(t)
	old := make([]TrackPoint, pruneBatch+1)
	for i := range old {
		old[i] = TrackPoint{Aircraft: "N00001", At: int64(i + 1)}
	}
	if err := db.CreateInBatches(old, 500).Error; err != nil {
		t.Fatal(err)
	}
	config.ACARSProcessorSettings.HTTPServer.Tracks = false
	config.ACARSProcessorSettings.Database.RetentionDays = 1
	if err := pruneDatabase(context.Background()); err != nil {
		t.Fatal(err)
	}
	var left int64
	if db.Model(&TrackPoint{}).Count(&left); left != 0 {
		t.Error("left:", left)
	}
}

func TestSightingKeepsFirstDecodedPosition(t *testing.T) {
	m := APMessage{
		ACARSProcessorPrefix + "DecodedLatitude":       30.5,
		ACARSProcessorPrefix + "DecodedLongitude":      -81.5,
		ACARSProcessorPrefix + "DecodedAltitudeFeet":   36000,
		ACARSProcessorPrefix + "DecodedPositionSource": "ADS-C",
	}
	var s sighting
	s.read(m)
	delete(m, ACARSProcessorPrefix+"DecodedAltitudeFeet")
	delete(m, ACARSProcessorPrefix+"DecodedPositionSource")
	s.read(m)
	if s.decoded.Source != "ADS-C" || s.decoded.AltitudeFeet == nil {
		t.Errorf("trimmed message replaced the position: %+v", s.decoded)
	}
}
