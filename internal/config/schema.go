package config

import (
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"reflect"
	"strings"

	"github.com/WPTK-org/better-acars-processor/v3/internal/annotators"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/filters"
	"github.com/WPTK-org/better-acars-processor/v3/internal/receivers"
	"github.com/invopop/jsonschema"

	log "github.com/sirupsen/logrus"
	"gopkg.in/yaml.v3"
)

var SchemaFilePath = "schema.json"

// The module's path, which with the folder under it names the package of each
// type a comment belongs to.
const modulePath = "github.com/WPTK-org/better-acars-processor/v3"

// Where editors fetch the schema from. Also the schema's $id.
const SchemaID = "https://raw.githubusercontent.com/WPTK-org/better-acars-processor/refs/heads/main/schema.json"

func GenerateSchema() (schemaUpdated bool) {
	log.Info(core.Content("Generating %s", SchemaFilePath))
	// Add comments to the schema from the code
	r := jsonschema.Reflector{}
	err := r.AddGoComments(modulePath, "./", jsonschema.WithFullComment())
	if err != nil {
		log.Fatal(core.Attention("unable to add comments to schema, %s", err))
	}
	// On Windows the folders are written with backslashes.
	for key, comment := range r.CommentMap {
		r.CommentMap[filepath.ToSlash(key)] = comment
	}

	// Generate the schema and save it as a file
	r.RequiredFromJSONSchemaTags = true
	schema := r.Reflect(&Config{})
	schema.ID = jsonschema.ID(SchemaID)
	markSchema(schema)
	// Where an anchor goes, which the check does not warn of either.
	schema.Definitions["Config"].PatternProperties = map[string]*jsonschema.Schema{"^x-": jsonschema.TrueSchema}
	out, err := json.MarshalIndent(schema, "", "  ")
	if err != nil {
		log.Fatal(core.Attention("unable to marshal schema, %s", err))
	}
	out = append(out, '\n')
	schemaUpdated = WriteGenerated(SchemaFilePath, out)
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
// Go files of dir and the folders under it, test files and hidden folders
// aside.
func extractStructFieldComments(dir string) (commentMap, error) {
	comments := make(commentMap)

	var paths []string
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case entry.IsDir():
			if path != dir && strings.HasPrefix(entry.Name(), ".") {
				return filepath.SkipDir
			}
		case strings.HasSuffix(path, ".go") && !strings.HasSuffix(path, "_test.go"):
			paths = append(paths, path)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	fset := token.NewFileSet()
	for _, path := range paths {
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

// markSchema adds the markers the web interface reads to the schema of Config.
//   - x-secret, x-path and x-sendsto, from the secret, path and sendsto tags, on
//     the item of a list or map for a setting that holds one;
//   - x-deprecated, on a setting whose comment starts with "Deprecated:";
//   - x-modules, the blocks of a filter, annotate or send step;
//   - x-options-only, on the Redact block, which has settings and no module to
//     choose.
func markSchema(root *jsonschema.Schema) {
	definition := func(s *jsonschema.Schema) *jsonschema.Schema {
		for s != nil && s.Ref != "" {
			s = root.Definitions[strings.TrimPrefix(s.Ref, "#/$defs/")]
		}
		return s
	}
	marked := map[*jsonschema.Schema]bool{}
	var mark func(s *jsonschema.Schema, t reflect.Type)
	mark = func(s *jsonschema.Schema, t reflect.Type) {
		for t.Kind() == reflect.Pointer {
			t = t.Elem()
		}
		s = definition(s)
		if s == nil {
			return
		}
		switch t.Kind() {
		case reflect.Slice, reflect.Array:
			mark(s.Items, t.Elem())
		case reflect.Map:
			mark(s.AdditionalProperties, t.Elem())
		case reflect.Struct:
			if marked[s] {
				return
			}
			marked[s] = true
			extra(s, "x-modules", moduleBlocks(t))
			if t == reflect.TypeFor[receivers.RedactStep]() {
				extra(s, "x-options-only", true)
			}
			for _, m := range members(t, "") {
				prop, ok := s.Properties.Get(m.Name)
				if !ok {
					continue
				}
				if strings.HasPrefix(prop.Description, "Deprecated:") {
					extra(prop, "x-deprecated", true)
				}
				// The marker belongs to the text, so for a list or map it is the item's.
				leaf, ft := prop, m.Field.Type
				for leaf != nil {
					ft = derefType(ft)
					if ft.Kind() == reflect.Slice || ft.Kind() == reflect.Array {
						leaf, ft = leaf.Items, ft.Elem()
					} else if ft.Kind() == reflect.Map {
						leaf, ft = leaf.AdditionalProperties, ft.Elem()
					} else {
						break
					}
				}
				if m.Field.Tag.Get("secret") == "true" {
					extra(leaf, "x-secret", true)
				}
				if m.Field.Tag.Get("path") == "true" {
					extra(leaf, "x-path", true)
				}
				if m.sendsTo() {
					extra(leaf, "x-sendsto", true)
				}
				mark(prop, m.Field.Type)
			}
		}
	}
	mark(root, reflect.TypeFor[Config]())
}

func derefType(t reflect.Type) reflect.Type {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	return t
}

// extra sets a marker on s. A nil value is no marker.
func extra(s *jsonschema.Schema, name string, value any) {
	if value == nil || s == nil {
		return
	}
	if s.Extras == nil {
		s.Extras = map[string]any{}
	}
	s.Extras[name] = value
}

// moduleBlocks are the names of the modules of a step type, in order, or nil
// for a type that has none.
func moduleBlocks(t reflect.Type) any {
	var modules []core.Module
	switch t {
	case reflect.TypeFor[filters.FilterStep]():
		for _, m := range new(filters.FilterStep).Modules() {
			modules = append(modules, m)
		}
	case reflect.TypeFor[annotators.AnnotateStep]():
		for _, m := range new(annotators.AnnotateStep).Modules() {
			modules = append(modules, m)
		}
	case reflect.TypeFor[receivers.ReceiverStep]():
		for _, m := range new(receivers.ReceiverStep).Modules() {
			modules = append(modules, m)
		}
	default:
		return nil
	}
	blocks := []string{}
	for _, m := range modules {
		blocks = append(blocks, m.Info().Block)
	}
	return blocks
}
