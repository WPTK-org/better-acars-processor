package config

import (
	"bytes"
	"fmt"
	"os"
	"reflect"
	"sort"
	"strings"

	"github.com/WPTK-org/better-acars-processor/v3/internal/annotators"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/filters"
	"github.com/WPTK-org/better-acars-processor/v3/internal/receivers"
	"github.com/mcuadros/go-defaults"
	log "github.com/sirupsen/logrus"
)

var (
	schemaLine = "# yaml-language-server: $schema=" + SchemaID + `
# This file (and schema.json) are automatically generated 
# from the code by running ./better-acars-processor -s

`
	FieldsDoc = `# Default Fields

> [!NOTE] 
> This file is generated like [schema.json](../schema.json) and
> [config_all_options.yaml](../examples/config_all_options.yaml). Every available field for
> every step that adds fields is listed.

> [!TIP]
> Any fields starting with "ACARSProcessor." are common fields added by
> ACARSProcessor to make it easier to work with different modules that do the
> same thing, for example ADSB-Exchange and Tar1090 both generating aircraft
> distances.

`
	sourceDoc         = "## Sources\n\n### ACARS Messages\n\n- %s\n\n### VDLM2 Messages\n\n- %s\n\n"
	FieldsDocPath     = "docs/default_fields.md"
	ExampleConfigPath = "examples/config_all_options.yaml"
)

func GenerateDocs() (updated bool) {
	log.Info(core.Content("Generating %s", ExampleConfigPath))
	// Generate an example config
	var defaultConfig Config
	// Since this is an array, we need to add an item so the defaults will
	// populate.
	defaultConfig.Steps = []ProcessingStep{{}}

	// We need to do this to set an example value since Options is a slice.
	defaultConfig.Steps[0].Send.Webhook.Headers = []receivers.WebHookReceiverHeaders{{
		Name:  "APIKey",
		Value: "1234abcdef",
	}}
	defaultConfig.Steps[0].Send.Discord.EmbedColorGradientSteps = []core.Color{
		{R: 0, G: 255, B: 0},
		{R: 255, G: 255, B: 0},
		{R: 255, G: 0, B: 0},
	}

	// One zone of each shape.
	defaultConfig.Steps[0].Filter.Geofence.Zones = []filters.GeofenceZone{
		{Name: "home", Center: "35.6244416,139.7753782", RadiusNm: 25},
		{Name: "bay", Polygon: []string{"35.7,139.7", "35.7,140.1", "35.4,140.1", "35.4,139.7"}},
	}

	// The order to try them in, with your own receiver first.
	defaultConfig.Steps[0].Annotate.ADSBProviders.Providers = []annotators.ADSBProvider{
		{Name: annotators.ProviderTar1090, URL: "http://tar1090/"},
		{Name: "adsb.lol"},
		{Name: "airplanes.live"},
		{Name: "adsb.fi"},
	}

	// You can select fields on ACARS JSON feeders
	ac := &defaultConfig.ACARSProcessorSettings.ACARSHub
	ac.ACARS.SelectedFields = ac.ACARS.GetDefaultFields()
	ac.VDLM2.SelectedFields = ac.VDLM2.GetDefaultFields()

	// One entry, so that its settings are listed.
	ac.Additional = []core.AdditionalConnectionConfig{{}}

	// You can also select them on Annotators, each of which has SelectedFields.
	for _, a := range defaultConfig.Steps[0].Annotate.Modules() {
		reflect.ValueOf(a).Elem().FieldByName("SelectedFields").Set(reflect.ValueOf(a.GetDefaultFields()))
	}

	// One entry, so that its settings are listed.
	defaultConfig.Steps[0].Filter.Builtin.Fields = []filters.FieldCondition{{}}

	defaultConfig.Steps[0].Filter.Builtin.WordAlerts = []filters.WordAlert{{Packs: []string{"medical"}}}

	defaults.SetDefaults(&defaultConfig)
	// go-defaults leaves pointers alone.
	if err := setPointerDefaults(reflect.ValueOf(&defaultConfig).Elem()); err != nil {
		log.Fatal(core.Attention("unable to set example values, %s", err))
	}
	configYaml, err := MarshalWithYAMLComments(defaultConfig, ".")
	if err != nil {
		log.Fatal(core.Attention("unable to marshal %s, %s", ExampleConfigPath, err))
	}

	// Add the schema line so editors can use it
	configYaml = append([]byte(schemaLine), configYaml...)
	if WriteGenerated(ExampleConfigPath, configYaml) {
		updated = true
	}

	// Generate a Markdown document of all fields
	log.Info(core.Content("Generating %s", FieldsDocPath))
	var acarsFields, vdlm2Fields []string
	am := core.ACARSMessage{}.GetDefaultFields()
	for field := range am {
		acarsFields = append(acarsFields, field)
	}
	sort.Strings(acarsFields)
	acarsFields = withUnits(acarsFields)
	vm := core.VDLM2Message{}.GetDefaultFields()
	for field := range vm {
		vdlm2Fields = append(vdlm2Fields, field)
	}
	sort.Strings(vdlm2Fields)
	vdlm2Fields = withUnits(vdlm2Fields)
	FieldsDoc = FieldsDoc +
		fmt.Sprintf(sourceDoc, strings.Join(acarsFields, "\n- "), strings.Join(vdlm2Fields, "\n- ")) +
		"## Annotators\n"
	for _, a := range (&annotators.AnnotateStep{}).Modules() {
		FieldsDoc = FieldsDoc + fmt.Sprintf("\n### %s\n\n- %s\n", a.Name(), strings.Join(withUnits(a.GetDefaultFields()), "\n- "))
	}
	// Not "updated || UpdateFile(...)": that skips writing the file when the
	// config example already changed, so a second run was needed.
	if WriteGenerated(FieldsDocPath, []byte(FieldsDoc)) {
		updated = true
	}

	return updated
}

// CheckGeneratedOnly is set by -s -check: nothing is written.
var CheckGeneratedOnly bool

// WriteGenerated writes a generated file and reports whether it changed, or,
// with -check, only whether it is out of date.
func WriteGenerated(path string, contents []byte) bool {
	if CheckGeneratedOnly {
		current, err := os.ReadFile(path)
		if err == nil && bytes.Equal(current, contents) {
			return false
		}
		log.Error(core.Attention("%s is out of date, run -s", path))
		return true
	}
	changed, err := core.UpdateFile(path, contents)
	if err != nil {
		log.Fatal(core.Attention("unable to write %s, %s", path, err))
	}
	if changed {
		log.Info(core.Success("Updated %s", path))
	}
	return changed
}

// The units of the fields that have one, by the last part of the field's name.
var fieldUnits = map[string]string{
	"AircraftAltitudeFeet":               "feet",
	"AircraftBarometerAltitudeFeet":      "feet",
	"AircraftBarometerAltitudeRateFeet":  "feet per minute",
	"AircraftDistanceKm":                 "kilometres",
	"AircraftDistanceMi":                 "miles",
	"AircraftDistanceNm":                 "nautical miles",
	"AltimeterBarometerFeet":             "feet",
	"AltimeterBarometerRateFeet":         "feet per minute",
	"AltimeterBarometerRateOfChangeFeet": "feet per minute",
	"AltimeterGeometricFeet":             "feet",
	"DirectionFromReceiverDegrees":       "degrees",
	"DistanceFromReceiverNm":             "nautical miles",
	"FrequencyHz":                        "Hz",
	"FrequencyMHz":                       "MHz",
	"GroundSpeedKnots":                   "knots",
	"NavAltimeterSettingHPa":             "hPa",
	"NavQNH":                             "hPa",
	"NoiseLevel":                         "dB, relative to the decoder's reference",
	"RSSISignalPowerdB":                  "dB, relative to the receiver's full scale",
	"SecondsSinceLastMessage":            "seconds",
	"SecondsSincePositionUpdated":        "seconds",
	"Seen":                               "seconds",
	"SeenPosition":                       "seconds",
	"SignalLevel":                        "dB, relative to the decoder's reference",
	"SignalLeveldB":                      "dB, relative to the decoder's reference",
	"SignaldBm":                          "dB, relative to the decoder's reference",
	"TrackDegrees":                       "degrees",
	"UnixTimestamp":                      "seconds",
	"UnixTimestampMs":                    "milliseconds",
}

// withUnits writes each field's unit after it.
func withUnits(fields []string) []string {
	out := make([]string, len(fields))
	for i, field := range fields {
		out[i] = field
		if unit, ok := fieldUnits[field[strings.LastIndex(field, ".")+1:]]; ok {
			out[i] += " (" + unit + ")"
		}
	}
	return out
}
