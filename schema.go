package main

import (
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"reflect"
	"strings"

	"github.com/invopop/jsonschema"

	log "github.com/sirupsen/logrus"
	"gopkg.in/yaml.v3"
)

var schemaFilePath = "schema.json"

// Where editors fetch the schema from. Also the schema's $id.
const schemaID = "https://raw.githubusercontent.com/WPTK-org/better-acars-processor/refs/heads/main/schema.json"

// jsonschema calls these while it reflects. Each gives SelectedFields the
// module's fields as an example.
func (ac ACARSConnectionConfig) JSONSchemaExtend(j *jsonschema.Schema) {
	addFieldExamples(j, ac.GetDefaultFields())
}

func (vc VDLM2ConnectionConfig) JSONSchemaExtend(j *jsonschema.Schema) {
	addFieldExamples(j, vc.GetDefaultFields())
}

func (t Tar1090Annotator) JSONSchemaExtend(j *jsonschema.Schema) {
	addFieldExamples(j, t.GetDefaultFields())
}

func (a ADSBExchangeAnnotator) JSONSchemaExtend(j *jsonschema.Schema) {
	addFieldExamples(j, a.GetDefaultFields())
}

func (a ADSBProvidersAnnotator) JSONSchemaExtend(j *jsonschema.Schema) {
	addFieldExamples(j, a.GetDefaultFields())
}

func (a AirlineAnnotator) JSONSchemaExtend(j *jsonschema.Schema) {
	addFieldExamples(j, a.GetDefaultFields())
}

func (a ADSBdbAnnotator) JSONSchemaExtend(j *jsonschema.Schema) {
	addFieldExamples(j, a.GetDefaultFields())
}

func (a LLMAnnotator) JSONSchemaExtend(j *jsonschema.Schema) {
	addFieldExamples(j, a.GetDefaultFields())
}

func (a AircraftDBAnnotator) JSONSchemaExtend(j *jsonschema.Schema) {
	addFieldExamples(j, a.GetDefaultFields())
}

func (a FAAAnnotator) JSONSchemaExtend(j *jsonschema.Schema) {
	addFieldExamples(j, a.GetDefaultFields())
}

func (a AirportsAnnotator) JSONSchemaExtend(j *jsonschema.Schema) {
	addFieldExamples(j, a.GetDefaultFields())
}

func (a WeatherAnnotator) JSONSchemaExtend(j *jsonschema.Schema) {
	addFieldExamples(j, a.GetDefaultFields())
}

func (a AirframesAnnotator) JSONSchemaExtend(j *jsonschema.Schema) {
	addFieldExamples(j, a.GetDefaultFields())
}

func (a GroundStationAnnotator) JSONSchemaExtend(j *jsonschema.Schema) {
	addFieldExamples(j, a.GetDefaultFields())
}

func (a LabelAnnotator) JSONSchemaExtend(j *jsonschema.Schema) {
	addFieldExamples(j, a.GetDefaultFields())
}

func (a WatchlistAnnotator) JSONSchemaExtend(j *jsonschema.Schema) {
	addFieldExamples(j, a.GetDefaultFields())
}

func (DiscordReceiver) JSONSchemaExtend(j *jsonschema.Schema) {
	fields := knownFields()
	facets, ok := j.Properties.Get("EmbedColorFacetFields")
	gradient, found := j.Properties.Get("EmbedColorGradientField")
	if !ok || !found {
		log.Fatal(Attention("the Discord schema lacks a color field"))
	}
	facets.Examples = append(facets.Examples, fields)
	for _, field := range fields {
		gradient.Examples = append(gradient.Examples, field)
	}
}

func addFieldExamples(j *jsonschema.Schema, fields []string) {
	s, ok := j.Properties.Get("SelectedFields")
	if !ok {
		log.Fatal(Attention("a schema that takes field examples has no SelectedFields"))
	}
	s.Examples = append(s.Examples, fields)
}

func GenerateSchema() (schemaUpdated bool) {
	log.Info(Content("Generating %s", schemaFilePath))
	// Add comments to the schema from the code
	r := jsonschema.Reflector{}
	err := r.AddGoComments("main", "./", jsonschema.WithFullComment())
	if err != nil {
		log.Fatal(Attention("unable to add comments to schema, %s", err))
	}

	// Generate the schema and save it as a file
	r.RequiredFromJSONSchemaTags = true
	schema := r.Reflect(&Config{})
	schema.ID = jsonschema.ID(schemaID)
	out, err := json.MarshalIndent(schema, "", "  ")
	if err != nil {
		log.Fatal(Attention("unable to marshal schema, %s", err))
	}
	out = append(out, '\n')
	schemaUpdated = writeGenerated(schemaFilePath, out)
	return schemaUpdated
}

// setPointerDefaults sets every nil pointer in v that has a `default` tag to
// the tag's value.
func setPointerDefaults(v reflect.Value) error {
	switch v.Kind() {
	case reflect.Slice:
		for i := range v.Len() {
			if err := setPointerDefaults(v.Index(i)); err != nil {
				return err
			}
		}
	case reflect.Struct:
		for i := range v.NumField() {
			field, info := v.Field(i), v.Type().Field(i)
			if !info.IsExported() {
				continue
			}
			tag := info.Tag.Get("default")
			if field.Kind() != reflect.Pointer || tag == "" || !field.IsNil() {
				if err := setPointerDefaults(field); err != nil {
					return err
				}
				continue
			}
			value := reflect.New(field.Type().Elem())
			if err := yaml.Unmarshal([]byte(tag), value.Interface()); err != nil {
				return fmt.Errorf("invalid default tag for field %s: %w", info.Name, err)
			}
			field.Set(value)
		}
	}
	return nil
}

type commentMap map[string]map[string]string

// MarshalWithYAMLComments marshals a Go value into YAML and injects
// Go doc comments (on struct fields) as YAML comments.
func MarshalWithYAMLComments(v interface{}, sourceDir string) ([]byte, error) {
	comments, err := extractStructFieldComments(sourceDir)
	if err != nil {
		return nil, err
	}

	node, err := encodeToYAMLNode(reflect.ValueOf(v), comments)
	if err != nil {
		return nil, err
	}

	return yaml.Marshal(node)
}

// encodeToYAMLNode walks a reflected value and encodes it into a yaml.Node,
// attaching comments if available.
func encodeToYAMLNode(val reflect.Value, comments commentMap) (*yaml.Node, error) {
	if !val.IsValid() {
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!null"}, nil
	}

	switch val.Kind() {
	case reflect.Struct:
		return encodeStructNode(val, comments)
	case reflect.Slice, reflect.Array:
		return encodeSequenceNode(val, comments)
	case reflect.Map:
		return encodeMapNode(val, comments)
	case reflect.Pointer, reflect.Interface:
		if val.IsNil() {
			return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!null", Value: "null"}, nil
		}
		return encodeToYAMLNode(val.Elem(), comments)
	default:
		node := &yaml.Node{}
		return node, node.Encode(val.Interface())
	}
}

// encodeStructNode handles struct types and places comments on their fields.
func encodeStructNode(val reflect.Value, comments commentMap) (*yaml.Node, error) {
	node := &yaml.Node{Kind: yaml.MappingNode}
	rt := val.Type()
	structComments := comments[rt.Name()]

	for i := 0; i < rt.NumField(); i++ {
		field := rt.Field(i)
		fieldVal := val.Field(i)

		// Ignore unexported or explicitly skipped fields
		if field.PkgPath != "" || field.Tag.Get("yaml") == "-" {
			continue
		}

		// Handle embedded (anonymous) fields by merging their fields inline
		if field.Anonymous {
			underlying := fieldVal

			// Skip nil pointers
			if underlying.Kind() == reflect.Pointer && underlying.IsNil() {
				continue
			}

			// Dereference until reaching the concrete value
			for underlying.Kind() == reflect.Pointer {
				underlying = underlying.Elem()
			}

			if underlying.Kind() == reflect.Struct {
				embeddedNode, err := encodeStructNode(underlying, comments)
				if err != nil {
					return nil, err
				}
				node.Content = append(node.Content, embeddedNode.Content...)
				continue
			}
		}

		// Choose field name or yaml tag
		key := field.Tag.Get("yaml")
		if key == "" {
			key = field.Name
		}
		keyNode := &yaml.Node{Kind: yaml.ScalarNode, Value: key}

		// Attach Go doc comment if found
		if structComments != nil {
			if comment, ok := structComments[field.Name]; ok {
				keyNode.HeadComment = goCommentToYAMLComment(comment)
			}
		}

		valNode, err := encodeToYAMLNode(fieldVal, comments)
		if err != nil {
			return nil, err
		}

		node.Content = append(node.Content, keyNode, valNode)
	}

	return node, nil
}

// encodeSequenceNode handles slices and arrays.
func encodeSequenceNode(val reflect.Value, comments commentMap) (*yaml.Node, error) {
	node := &yaml.Node{Kind: yaml.SequenceNode}
	for i := 0; i < val.Len(); i++ {
		elemNode, err := encodeToYAMLNode(val.Index(i), comments)
		if err != nil {
			return nil, err
		}
		node.Content = append(node.Content, elemNode)
	}
	return node, nil
}

// encodeMapNode handles map types.
func encodeMapNode(val reflect.Value, comments commentMap) (*yaml.Node, error) {
	node := &yaml.Node{Kind: yaml.MappingNode}
	for _, key := range val.MapKeys() {
		keyNode := &yaml.Node{Kind: yaml.ScalarNode, Value: fmt.Sprint(key.Interface())}

		valNode, err := encodeToYAMLNode(val.MapIndex(key), comments)
		if err != nil {
			return nil, err
		}

		node.Content = append(node.Content, keyNode, valNode)
	}
	return node, nil
}

// goCommentToYAMLComment converts Go-style doc comments into YAML comments.
func goCommentToYAMLComment(c string) string {
	lines := strings.Split(c, "\n")
	var out []string
	for _, line := range lines {
		line = strings.TrimSpace(line)
		switch {
		case line == "":
			continue
		case line == "//":
			out = append(out, "#")
		case strings.HasPrefix(line, "//"):
			out = append(out, strings.TrimSpace(line[2:]))
		default:
			out = append(out, line)
		}
	}
	return strings.Join(out, "\n")
}

// extractStructFieldComments collects the doc comments on struct fields in the
// Go files of dir, test files aside.
func extractStructFieldComments(dir string) (commentMap, error) {
	comments := make(commentMap)

	paths, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		return nil, err
	}

	fset := token.NewFileSet()
	for _, path := range paths {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, path, nil, parser.ParseComments)
		if err != nil {
			return nil, err
		}

		for _, decl := range file.Decls {
			genDecl, ok := decl.(*ast.GenDecl)
			if !ok {
				continue
			}
			for _, spec := range genDecl.Specs {
				typeSpec, ok := spec.(*ast.TypeSpec)
				if !ok {
					continue
				}
				structType, ok := typeSpec.Type.(*ast.StructType)
				if !ok {
					continue
				}

				fieldComments := make(map[string]string)
				for _, field := range structType.Fields.List {
					if len(field.Names) == 0 || field.Doc == nil {
						continue
					}
					fieldComments[field.Names[0].Name] = field.Doc.Text()
				}

				if len(fieldComments) > 0 {
					comments[typeSpec.Name.Name] = fieldComments
				}
			}
		}
	}

	return comments, nil
}

// A step with nothing in it does nothing.
func (ProcessingStep) JSONSchemaExtend(j *jsonschema.Schema) {
	one := uint64(1)
	j.MinProperties = &one
}
