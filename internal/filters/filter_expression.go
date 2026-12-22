package main

import (
	"math"
	"sync"

	"github.com/expr-lang/expr"
	"github.com/expr-lang/expr/vm"
)

// expressionEnv is what an Expression can read. A number the message does not
// have is NaN, which is neither above nor below anything.
type expressionEnv struct {
	Text, Label, TailCode, FlightNumber, ICAO, StationID, From, Kind string
	DistanceNm, DistanceMi, SignalLeveldB, FrequencyMHz              float64
	Emergency                                                        bool
	Fields                                                           map[string]any `expr:"fields"`
}

func expressionValues(m APMessage) expressionEnv {
	text := func(name string) string { return GetAPMessageCommonFieldAsString(m, name) }
	number := func(name string) float64 {
		if f, ok := toFloat(m[ACARSProcessorPrefix+name]); ok && !unreported(name, f) {
			return f
		}
		return math.NaN()
	}
	emergency, _ := emergencyStatus(m)
	frequency := frequencyMHz(m)
	if frequency == 0 {
		frequency = math.NaN()
	}
	return expressionEnv{
		Text: text("MessageText"), Label: text("Label"), TailCode: text("TailCode"),
		FlightNumber: text("FlightNumber"), ICAO: text("ICAO"), StationID: text("StationId"),
		From: text("From"), Kind: text("Kind"),
		DistanceNm: number("AircraftDistanceNm"), DistanceMi: number("AircraftDistanceMi"),
		SignalLeveldB: number(signalField), FrequencyMHz: frequency,
		Emergency: emergency, Fields: m,
	}
}

// Compiled expressions by their text.
var expressions sync.Map

func compileExpression(source string) (*vm.Program, error) {
	if program, ok := expressions.Load(source); ok {
		return program.(*vm.Program), nil
	}
	program, err := expr.Compile(source, expr.Env(expressionEnv{}), expr.AsBool())
	if err != nil {
		return nil, err
	}
	expressions.Store(source, program)
	return program, nil
}

func init() {
	BuiltinFilterFunctions["Expression"] = func(f BuiltinFilter, m APMessage) (bool, string, error) {
		program, err := compileExpression(f.Expression)
		if err != nil {
			return false, "", err
		}
		keep, err := expr.Run(program, expressionValues(m))
		if err != nil {
			return false, "", err
		}
		return keep != true, "", nil
	}
}
