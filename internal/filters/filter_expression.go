package filters

import (
	"math"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/expr-lang/expr"
	"github.com/expr-lang/expr/ast"
	"github.com/expr-lang/expr/parser"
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

func expressionValues(m core.APMessage) expressionEnv {
	text := func(name string) string { return core.GetAPMessageCommonFieldAsString(m, name) }
	number := func(name string) float64 {
		if f, ok := core.ToFloat(m[core.ACARSProcessorPrefix+name]); ok {
			return f
		}
		return math.NaN()
	}
	emergency, _ := EmergencyStatus(m)
	frequency := core.FrequencyMHz(m)
	if frequency == 0 {
		frequency = math.NaN()
	}
	return expressionEnv{
		Text: text("MessageText"), Label: text("Label"), TailCode: text("TailCode"),
		FlightNumber: text("FlightNumber"), ICAO: text("ICAO"), StationID: text("StationId"),
		From: text("From"), Kind: text("Kind"),
		DistanceNm: number("AircraftDistanceNm"), DistanceMi: number("AircraftDistanceMi"),
		SignalLeveldB: number(SignalField), FrequencyMHz: frequency,
		Emergency: emergency, Fields: m,
	}
}

// CompileExpression compiles the Expression, if there is one, and keeps the result
// in the filter, so that it goes when its config does.
func (f *BuiltinFilter) CompileExpression() (err error) {
	if f.Expression == "" {
		return nil
	}
	f.program, err = expr.Compile(f.Expression, expr.Env(expressionEnv{}), expr.AsBool())
	return err
}

// fieldNamed is the name in fields["name"]. ok is false for any other node.
func fieldNamed(node ast.Node) (name string, ok bool) {
	member, isMember := node.(*ast.MemberNode)
	if !isMember {
		return "", false
	}
	of, _ := member.Node.(*ast.IdentifierNode)
	text, _ := member.Property.(*ast.StringNode)
	if of == nil || of.Value != "fields" || text == nil {
		return "", false
	}
	return text.Value, true
}

// readsMissing tells whether the program reads a field m does not have.
func readsMissing(program *vm.Program, m core.APMessage) bool {
	return ast.Find(program.Node(), func(node ast.Node) bool {
		name, ok := fieldNamed(node)
		return ok && m[name] == nil
	}) != nil
}

// expressionFields is what an expression reads, as the check of names wants it.
func expressionFields(source string) core.FieldSetting {
	setting := core.FieldSetting{Name: "Expression"}
	tree, err := parser.Parse(source)
	if err != nil {
		return setting
	}
	isFrom := func(node ast.Node) bool {
		variable, _ := node.(*ast.IdentifierNode)
		name, _ := fieldNamed(node)
		return variable != nil && variable.Value == "From" || name == core.ACARSProcessorPrefix+"From"
	}
	visit := func(node ast.Node, look func(ast.Node)) {
		ast.Find(node, func(n ast.Node) bool {
			look(n)
			return false
		})
	}
	visit(tree.Node, func(node ast.Node) {
		if name, ok := fieldNamed(node); ok {
			setting.Fields = append(setting.Fields, name)
		}
		if compared, ok := node.(*ast.BinaryNode); ok && (isFrom(compared.Left) || isFrom(compared.Right)) {
			visit(compared, func(n ast.Node) {
				if text, ok := n.(*ast.StringNode); ok {
					setting.FromTexts = append(setting.FromTexts, text.Value)
				}
			})
		}
	})
	return setting
}

func init() {
	BuiltinFilterFunctions["Expression"] = func(f BuiltinFilter, m core.APMessage) (bool, string, error) {
		// Loading a config compiles it: only a filter made by hand has none yet.
		if f.program == nil {
			if err := f.CompileExpression(); err != nil {
				return false, "", err
			}
		}
		keep, err := expr.Run(f.program, expressionValues(m))
		// The usual reason: nothing can be compared with a value that is not there.
		if err != nil && readsMissing(f.program, m) {
			return false, "", core.ErrNoData
		}
		if err != nil {
			return false, "", err
		}
		return keep != true, "", nil
	}
}
