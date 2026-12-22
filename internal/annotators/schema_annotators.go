package annotators

import (
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/invopop/jsonschema"
)

func (t Tar1090Annotator) JSONSchemaExtend(j *jsonschema.Schema) {
	core.AddFieldExamples(j, t.GetDefaultFields())
}

func (a ADSBExchangeAnnotator) JSONSchemaExtend(j *jsonschema.Schema) {
	core.AddFieldExamples(j, a.GetDefaultFields())
}

func (a ADSBProvidersAnnotator) JSONSchemaExtend(j *jsonschema.Schema) {
	core.AddFieldExamples(j, a.GetDefaultFields())
}

func (a AirlineAnnotator) JSONSchemaExtend(j *jsonschema.Schema) {
	core.AddFieldExamples(j, a.GetDefaultFields())
}

func (a ADSBdbAnnotator) JSONSchemaExtend(j *jsonschema.Schema) {
	core.AddFieldExamples(j, a.GetDefaultFields())
}

func (a LLMAnnotator) JSONSchemaExtend(j *jsonschema.Schema) {
	core.AddFieldExamples(j, a.GetDefaultFields())
}

func (a AircraftDBAnnotator) JSONSchemaExtend(j *jsonschema.Schema) {
	core.AddFieldExamples(j, a.GetDefaultFields())
}

func (a FAAAnnotator) JSONSchemaExtend(j *jsonschema.Schema) {
	core.AddFieldExamples(j, a.GetDefaultFields())
}

func (a AirportsAnnotator) JSONSchemaExtend(j *jsonschema.Schema) {
	core.AddFieldExamples(j, a.GetDefaultFields())
}

func (a WeatherAnnotator) JSONSchemaExtend(j *jsonschema.Schema) {
	core.AddFieldExamples(j, a.GetDefaultFields())
}

func (a AirframesAnnotator) JSONSchemaExtend(j *jsonschema.Schema) {
	core.AddFieldExamples(j, a.GetDefaultFields())
}

func (a GroundStationAnnotator) JSONSchemaExtend(j *jsonschema.Schema) {
	core.AddFieldExamples(j, a.GetDefaultFields())
}

func (a LabelAnnotator) JSONSchemaExtend(j *jsonschema.Schema) {
	core.AddFieldExamples(j, a.GetDefaultFields())
}

func (a WatchlistAnnotator) JSONSchemaExtend(j *jsonschema.Schema) {
	core.AddFieldExamples(j, a.GetDefaultFields())
}
