package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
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
		recordPosition(m)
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
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil || len(list) != 2 || list[0].Aircraft != "N00001" || list[0].Positions != 7 {
		t.Errorf("%v %s", err, w.Body)
	}
}

func TestTracksAreOffAndPruned(t *testing.T) {
	trackDB(t)
	old := fix("N00001", 0, 1, 2)
	recordPosition(old)
	fresh := at("N00002", 1, 2)
	recordPosition(fresh)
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
	recordPosition(m)
	var fix TrackPoint
	if err := db.First(&fix).Error; err != nil || fix.Source != "ADS-B" || fix.AltitudeFeet == nil || *fix.AltitudeFeet != 35000 {
		t.Errorf("%v %+v", err, fix)
	}
}
