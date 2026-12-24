package app_test

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/annotators"
	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/filters"
	"github.com/WPTK-org/better-acars-processor/v3/internal/receivers"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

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
	testutil.TrackDB(t)
	uplink := testutil.Fix("N00001", 100, 10, 10)
	uplink[core.ACARSProcessorPrefix+"From"] = core.FromGroundStation
	for _, m := range []core.APMessage{
		// A first position far from the rest.
		testutil.Fix("N00001", 0, -30, 20),
		testutil.Fix("N00001", 120, 40.1, -75),
		testutil.Fix("N00001", 60, 40, -75), // late, but sorted by its time
		// A degree in a minute is 3600 knots.
		testutil.Fix("N00001", 180, 41.1, -75),
		testutil.Fix("N00001", 240, 40.2, -75),
		testutil.Fix("N00001", 240, 40.2, -75),
		uplink,
		testutil.Message("", "N00001", "H1", "", "no position"),
		// Another leg, two hours on.
		testutil.Fix("N00001", 7500, 45, -70),
		testutil.Fix("N00002", 0, 1, 2),
	} {
		app.RecordPosition(core.SightingOf(m))
	}
	code, track := testutil.GetTrack(t, "/api/tracks/n00001")
	want := [][][]float64{{{-75, 40}, {-75, 40.1}, {-75, 40.2}}, {{-70, 45}}}
	if got := legs(t, track); code != 200 || !slices.EqualFunc(got, want, func(a, b [][]float64) bool { return slices.EqualFunc(a, b, slices.Equal[[]float64]) }) {
		t.Errorf("%d %v, want %v", code, got, want)
	}
	if code, _ := testutil.GetTrack(t, "/api/tracks/N99999"); code != 404 {
		t.Error("unknown aircraft:", code)
	}
	w := httptest.NewRecorder()
	host := newHost(t, app.HostOptions{ConfigDir: t.TempDir()})
	host.Attach(&app.Runner{Tracks: true, DB: core.DB})
	req := httptest.NewRequest(http.MethodGet, "/api/tracks", nil)
	req.Host = "127.0.0.1"
	req.AddCookie(host.TestSessionAt(host.Addr()))
	host.Handler().ServeHTTP(w, req)
	var list []app.TrackSummary
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil || len(list) != 2 || list[0].Aircraft != "N00001" || list[0].Positions != 6 {
		t.Errorf("%v %s", err, w.Body)
	}
}

func TestTracksAreOffAndPruned(t *testing.T) {
	testutil.TrackDB(t)
	old := testutil.Fix("N00001", 0, 1, 2)
	app.RecordPosition(core.SightingOf(old))
	fresh := testutil.At("N00002", 1, 2)
	app.RecordPosition(core.SightingOf(fresh))
	core.Settings.Database.RetentionDays = 1
	if err := app.PruneDatabase(context.Background()); err != nil {
		t.Fatal(err)
	}
	var left []string
	core.DB.Model(&app.TrackPoint{}).Pluck("aircraft", &left)
	if !slices.Equal(left, []string{"N00002"}) {
		t.Error("left:", left)
	}
	core.Settings.HTTPServer.Tracks = false
	if code, _ := testutil.GetTrack(t, "/api/tracks"); code != 404 {
		t.Error("tracks off:", code)
	}
}

// Tracks do not need an address: the web server is on without one.
func TestCheckTracks(t *testing.T) {
	err := config.CheckSettings(core.ACARSProcessorSettings{HTTPServer: core.HTTPServerConfig{Tracks: true}})
	if err != nil {
		t.Error("Tracks without an Address was refused:", err)
	}
}

// An annotator's altitude goes with its position.
func TestTrackADSBAltitude(t *testing.T) {
	testutil.TrackDB(t)
	m := core.MergeAPMessages(testutil.Message("", "N00001", "H1", "", ""), core.FormatAsAPMessage(struct {
		A annotators.Altitude `ap:"AircraftBarometerAltitudeFeet"`
	}{35000}, "Made"))
	m[core.ACARSProcessorPrefix+"AircraftLatitude"], m[core.ACARSProcessorPrefix+"AircraftLongitude"] = 40.0, -75.0
	app.RecordPosition(core.SightingOf(m))
	var fix app.TrackPoint
	if err := core.DB.First(&fix).Error; err != nil || fix.Source != "ADS-B" || fix.AltitudeFeet == nil || *fix.AltitudeFeet != 35000 {
		t.Errorf("%v %+v", err, fix)
	}
}

// Tracks and the geofence go by where the message says its aircraft is, also
// when SelectedFields leaves that out of what is sent on.
func TestPositionWithoutSelectedFields(t *testing.T) {
	testutil.TrackDB(t)
	if err := core.DB.AutoMigrate(core.ACARSMessage{}); err != nil {
		t.Fatal(err)
	}
	only := []string{"ACARSProcessor.MessageText"}
	core.Settings.ACARSHub.ACARS.SelectedFields = only
	p := app.NewPipeline([]config.ProcessingStep{
		{Filter: filters.FilterStep{SelectedFields: only}},
		{Filter: filters.FilterStep{Geofence: testutil.Geofence(filters.ZoneInside, filters.GeofenceZone{Name: "far", Center: "0,10", RadiusNm: 1})}},
	}, core.NewStore())
	p.Tracks, p.Records = true, app.NewRecordStore(time.Now())
	q := app.NewMessageQueue(10)
	send := func(block string) {
		app.Ingest("test", "", []byte(`{"tail":"N999ZZ","block_id":"`+block+`","label":"80","timestamp":1800000000,"text":"3N01 POSRPT 0001/01 KAAA/KBBB .N999ZZ/POS N 31.500W 82.250/FOB 39"}`), q, q.Add)
		p.Process(<-q.Messages)
	}
	send("1")
	if last := p.Records.List()[0]; last.Outcome.State != core.StateFiltered {
		t.Errorf("the geofence did not see the position: %+v", last.Outcome)
	}
	var points []app.TrackPoint
	if err := core.DB.Find(&points).Error; err != nil || len(points) != 1 || points[0].Aircraft != "N999ZZ" || points[0].Latitude != 31.5 {
		t.Errorf("%v: %+v", err, points)
	}
	// From a ground station, the same text is no position.
	send("A")
	if last := p.Records.List()[0]; last.Outcome.State != core.StateFinished {
		t.Errorf("a ground station's position was fenced: %+v", last.Outcome)
	}
}

// What a ground station says is not where the aircraft is. What ADS-B says of
// the aircraft is, whoever sent the message.
func TestUplinkPositions(t *testing.T) {
	testutil.TrackDB(t)
	uplink := func(tail string) core.APMessage {
		m := testutil.Fix(tail, 0, 40, -75)
		m[core.ACARSProcessorPrefix+"From"] = core.FromGroundStation
		return m
	}
	far := filters.GeofenceZone{Name: "annotated", Center: "10,10", RadiusNm: 10}
	for _, mode := range []string{filters.ZoneInside, filters.ZoneEnter} {
		f := testutil.Geofence(mode, testutil.TestCircle)
		f.FilterOnFailure = true
		if filtered, reason, _ := f.Filter(nil, uplink("N00001")); !filtered || reason != "no position" {
			t.Errorf("%s: %v %q", mode, filtered, reason)
		}
	}
	m := uplink("N00002")
	m[core.ACARSProcessorPrefix+"AircraftLatitude"], m[core.ACARSProcessorPrefix+"AircraftLongitude"] = 10.0, 10.0
	m[core.ACARSProcessorPrefix+"UnixTimestampMs"] = time.Now().UnixMilli()
	if filtered, reason, _ := testutil.Geofence(filters.ZoneInside, far).Filter(nil, m); filtered {
		t.Error("the annotator's position was not used:", reason)
	}
	app.RecordPosition(core.SightingOf(uplink("N00001")))
	app.RecordPosition(core.SightingOf(m))
	var points []app.TrackPoint
	if err := core.DB.Find(&points).Error; err != nil || len(points) != 1 || points[0].Source != "ADS-B" || points[0].Latitude != 10 {
		t.Errorf("%v %+v", err, points)
	}
}

// An annotator says where an aircraft is now, which for an old message is not
// where it was said from; and a message tried again is kept once.
func TestTrackOldAndRepeated(t *testing.T) {
	testutil.TrackDB(t)
	adsb := func(tail string, age time.Duration, latitude float64) core.APMessage {
		return core.APMessage{core.ACARSProcessorPrefix + "TailCode": tail, core.ACARSProcessorPrefix + "UnixTimestampMs": time.Now().Add(-age).UnixMilli(),
			core.ACARSProcessorPrefix + "AircraftLatitude": latitude, core.ACARSProcessorPrefix + "AircraftLongitude": 10.0}
	}
	app.RecordPosition(core.SightingOf(adsb("N00001", time.Hour, 10)))
	recent := adsb("N00002", time.Minute, 10)
	app.RecordPosition(core.SightingOf(recent))
	recent[core.ACARSProcessorPrefix+"AircraftLatitude"] = 10.1
	app.RecordPosition(core.SightingOf(recent))
	// The message's own position holds however old it is.
	app.RecordPosition(core.SightingOf(testutil.Fix("N00003", 0, 1, 2)))
	app.RecordPosition(core.SightingOf(testutil.Fix("N00003", 0, 1, 2)))
	var got []string
	core.DB.Model(&app.TrackPoint{}).Order("aircraft").Pluck("aircraft", &got)
	if !slices.Equal(got, []string{"N00002", "N00003"}) {
		t.Error("kept:", got)
	}
}

// A line across the antimeridian is cut there, as GeoJSON has it.
func TestTrackAntimeridian(t *testing.T) {
	testutil.TrackDB(t)
	app.RecordPosition(core.SightingOf(testutil.Fix("N00001", 0, 10, 179.9)))
	app.RecordPosition(core.SightingOf(testutil.Fix("N00001", 120, 10.2, -179.9)))
	_, track := testutil.GetTrack(t, "/api/tracks/N00001")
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
	testutil.TrackDB(t)
	points := make([]app.TrackPoint, app.TrackListPoints+10)
	for i := range points {
		points[i] = app.TrackPoint{Aircraft: "N00002", At: int64(1000 + i)}
	}
	points[0].Aircraft = "N00001"
	if err := core.DB.CreateInBatches(points, 500).Error; err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	host := newHost(t, app.HostOptions{ConfigDir: t.TempDir()})
	host.Attach(&app.Runner{Tracks: true, DB: core.DB})
	req := httptest.NewRequest(http.MethodGet, "/api/tracks", nil)
	req.Host = "127.0.0.1"
	req.AddCookie(host.TestSessionAt(host.Addr()))
	host.Handler().ServeHTTP(w, req)
	var list []app.TrackSummary
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil || len(list) != 1 || list[0].Positions != app.TrackListPoints {
		t.Errorf("%v %s", err, w.Body)
	}
	for _, column := range []string{"aircraft", "icao"} {
		var plan []struct{ Detail string }
		if err := core.DB.Raw("EXPLAIN QUERY PLAN SELECT * FROM track_points WHERE " + column + " = 'x' ORDER BY at DESC, id DESC LIMIT 10").Scan(&plan).Error; err != nil {
			t.Fatal(err)
		}
		if len(plan) != 1 || !strings.HasPrefix(plan[0].Detail, "SEARCH track_points USING INDEX") {
			t.Errorf("%s: %+v", column, plan)
		}
	}
}

// Positions kept by an earlier run are pruned also once Tracks is off.
func TestTracksPrunedWhenOff(t *testing.T) {
	testutil.TrackDB(t)
	old := make([]app.TrackPoint, app.PruneBatch+1)
	for i := range old {
		old[i] = app.TrackPoint{Aircraft: "N00001", At: int64(i + 1)}
	}
	if err := core.DB.CreateInBatches(old, 500).Error; err != nil {
		t.Fatal(err)
	}
	core.Settings.HTTPServer.Tracks = false
	core.Settings.Database.RetentionDays = 1
	if err := app.PruneDatabase(context.Background()); err != nil {
		t.Fatal(err)
	}
	var left int64
	if core.DB.Model(&app.TrackPoint{}).Count(&left); left != 0 {
		t.Error("left:", left)
	}
}

func TestSightingKeepsFirstDecodedPosition(t *testing.T) {
	m := core.APMessage{
		core.ACARSProcessorPrefix + "DecodedLatitude":       30.5,
		core.ACARSProcessorPrefix + "DecodedLongitude":      -81.5,
		core.ACARSProcessorPrefix + "DecodedAltitudeFeet":   36000,
		core.ACARSProcessorPrefix + "DecodedPositionSource": "ADS-C",
	}
	var s core.Sighting
	s.Read(m)
	delete(m, core.ACARSProcessorPrefix+"DecodedAltitudeFeet")
	delete(m, core.ACARSProcessorPrefix+"DecodedPositionSource")
	s.Read(m)
	if s.Decoded.Source != "ADS-C" || s.Decoded.AltitudeFeet == nil {
		t.Errorf("trimmed message replaced the position: %+v", s.Decoded)
	}
}

// The tracks name aircraft and where they were, to anyone who reaches the
// server, so none are kept when a step redacts: also not of a message that a
// filter stops before it is redacted.
func TestNoTracksWhenAStepRedacts(t *testing.T) {
	redact := receivers.RedactStep{Enabled: true}
	for name, steps := range map[string][]config.ProcessingStep{
		"removed":                       {{Redact: redact}},
		"hashed":                        {{Redact: receivers.RedactStep{Enabled: true, Identifiers: "hash", Salt: "made-up-salt-16-characters"}}},
		"stopped by the redacting step": {{Redact: redact, Filter: filters.FilterStep{Builtin: filters.BuiltinFilter{Labels: []string{"80"}}}}},
		"stopped before it":             {{Filter: filters.FilterStep{Builtin: filters.BuiltinFilter{Labels: []string{"80"}}}}, {Redact: redact}},
	} {
		t.Run(name, func(t *testing.T) {
			testutil.TrackDB(t)
			p := app.NewPipeline(steps, core.NewStore())
			p.Tracks = true
			p.Process(core.APMessageQeueueItem{APMessage: testutil.Fix("N00001", 0, 40, -75)})
			var points []app.TrackPoint
			if err := core.DB.Find(&points).Error; err != nil || len(points) != 0 {
				t.Errorf("%v: kept %+v", err, points)
			}
		})
	}
}

// The positions are read from the database of the run the request found. One that
// ends meanwhile is not running; it is no failure to read.
func TestTracksDuringAReload(t *testing.T) {
	a := newApplyEnv(t, "ACARSProcessorSettings:\n  LogLevel: error\n  HTTPServer: {Tracks: true}\nSteps: []\n")
	stop := make(chan struct{})
	var clients sync.WaitGroup
	for range 4 {
		cookie := a.e.host.TestSession()
		clients.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
				}
				if w := a.e.do("GET", "/api/tracks", nil, withCookie(cookie), from(localClient)); w.Code != http.StatusOK && w.Code != http.StatusServiceUnavailable {
					t.Errorf("status %d: %s", w.Code, w.Body)
					return
				}
			}
		})
	}
	for range 10 {
		wantStatus(t, a.post("/api/reload", "{}"), http.StatusAccepted)
		a.job()
	}
	close(stop)
	clients.Wait()
}

// A message dated far ahead, by a decoder with a wrong clock, does not lead the
// list for good: its position is dated when it came.
func TestTrackPositionDatedAhead(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	core.Settings.HTTPServer.Tracks = true
	testutil.OpenDB(t, ":memory:")
	if err := app.Migrate(); err != nil {
		t.Fatal(err)
	}
	for tail, ahead := range map[string]time.Duration{"N00001": 100 * 365 * 24 * time.Hour, "N00002": time.Hour} {
		app.RecordPosition(core.Sighting{Tail: tail, At: time.Now().Add(ahead).UnixMilli(), Decoded: core.NewPosition(40, -70, "ACARS")})
	}
	var kept []app.TrackPoint
	if err := core.DB.Order("aircraft").Find(&kept).Error; err != nil || len(kept) != 2 {
		t.Fatalf("%v (%v)", kept, err)
	}
	if off := time.Since(time.UnixMilli(kept[0].At)).Abs(); off > time.Minute {
		t.Errorf("dated %s", time.UnixMilli(kept[0].At))
	}
	if ahead := time.Until(time.UnixMilli(kept[1].At)); ahead < 50*time.Minute {
		t.Errorf("a clock an hour fast: dated %s", time.UnixMilli(kept[1].At))
	}
}
