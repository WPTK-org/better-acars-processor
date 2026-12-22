package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	log "github.com/sirupsen/logrus"
)

type refuseNetwork struct{ urls []string }

func (r *refuseNetwork) RoundTrip(req *http.Request) (*http.Response, error) {
	r.urls = append(r.urls, req.URL.String())
	return nil, errors.New("no network in tests")
}

// blockNetwork makes the shared HTTP client fail and records what was asked for.
func blockNetwork(t *testing.T) *refuseNetwork {
	r := &refuseNetwork{}
	old := httpClient.Transport
	httpClient.Transport = r
	t.Cleanup(func() { httpClient.Transport = old })
	return r
}

func restoreLogLevel(t *testing.T) {
	level := log.GetLevel()
	t.Cleanup(func() { log.SetLevel(level) })
}

func TestEmptyRegistrationMakesNoRequest(t *testing.T) {
	network := blockNetwork(t)
	newPhotoCache().getImageByRegistration("")
	if len(network.urls) != 0 {
		t.Errorf("requested %v for an empty registration", network.urls)
	}
}

func TestGenerateDocsWritesBothFilesInOneRun(t *testing.T) {
	network := blockNetwork(t)
	restoreLogLevel(t)
	oldExample, oldFields, oldDoc := exampleConfigPath, fieldsDocPath, fieldsDoc
	t.Cleanup(func() { exampleConfigPath, fieldsDocPath, fieldsDoc = oldExample, oldFields, oldDoc })
	dir := t.TempDir()
	exampleConfigPath = filepath.Join(dir, "config_all_options.yaml")
	fieldsDocPath = filepath.Join(dir, "default_fields.md")

	// Neither file exists, so the example config counts as changed. That must
	// not stop the fields document from being written.
	GenerateDocs()

	for _, path := range []string{exampleConfigPath, fieldsDocPath} {
		if _, err := os.Stat(path); err != nil {
			t.Errorf("not written: %v", err)
		}
	}
	if len(network.urls) != 0 {
		t.Errorf("generation used the network: %v", network.urls)
	}
}

func TestGenerateSchemaHasIDAndIsIndented(t *testing.T) {
	blockNetwork(t)
	restoreLogLevel(t)
	// GenerateSchema reads Go comments from "./" and writes to a relative path.
	dir, err := os.MkdirTemp(".", "test-schema-")
	if err != nil {
		t.Fatal(err)
	}
	old := schemaFilePath
	t.Cleanup(func() {
		schemaFilePath = old
		if err := os.RemoveAll(dir); err != nil {
			t.Error(err)
		}
	})
	schemaFilePath = filepath.Join(dir, "schema.json")

	GenerateSchema()

	got, err := os.ReadFile(schemaFilePath)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"\n  \"$id\": \"" + schemaID + "\"", "\n  \"$defs\": {"} {
		if !strings.Contains(string(got), want) {
			t.Errorf("schema lacks %q", want)
		}
	}
}

// The example shows each pointer's own example value, not true for all.
func TestExampleConfigPointerValues(t *testing.T) {
	restoreLogLevel(t)
	oldExample, oldFields, oldDoc := exampleConfigPath, fieldsDocPath, fieldsDoc
	t.Cleanup(func() { exampleConfigPath, fieldsDocPath, fieldsDoc = oldExample, oldFields, oldDoc })
	dir := t.TempDir()
	exampleConfigPath = filepath.Join(dir, "config_all_options.yaml")
	fieldsDocPath = filepath.Join(dir, "default_fields.md")
	GenerateDocs()
	got := readFile(t, exampleConfigPath)
	for _, want := range []string{"HasText: false\n", "FreetextTermPresent: false\n", "FromTower: true\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("example lacks %q", want)
		}
	}
}

// An empty step is flagged by editors.
func TestSchemaRejectsEmptyStep(t *testing.T) {
	var schema struct {
		Defs map[string]struct {
			MinProperties int `json:"minProperties"`
		} `json:"$defs"`
	}
	if err := json.Unmarshal([]byte(readFile(t, "schema.json")), &schema); err != nil {
		t.Fatal(err)
	}
	if got := schema.Defs["ProcessingStep"].MinProperties; got != 1 {
		t.Errorf("minProperties = %d, want 1", got)
	}
}

// Generating does not change the log level, and each SelectedFields gets
// examples.
func TestGeneratorLeavesLogLevelAlone(t *testing.T) {
	restoreLogLevel(t)
	old := schemaFilePath
	t.Cleanup(func() { schemaFilePath = old })
	schemaFilePath = filepath.Join(t.TempDir(), "schema.json")
	log.SetLevel(log.WarnLevel)
	GenerateSchema()
	if got := log.GetLevel(); got != log.WarnLevel {
		t.Errorf("level = %v", got)
	}
	got := readFile(t, schemaFilePath)
	if !strings.Contains(got, `"http://tar1090/"`) {
		t.Error("schema lacks the tar1090 URL example")
	}
}

// The source folder is given, not taken from whoever called, and test files in
// it are not read.
func TestCommentsComeFromTheGivenFolder(t *testing.T) {
	dir := t.TempDir()
	for name, source := range map[string]string{
		"a.go":      "package main\n\ntype ProcessingStep struct {\n\t// From the folder.\n\tFilter int\n}\n",
		"a_test.go": "package main\n\ntype FilterStep struct {\n\t// From a test.\n\tBuiltin int\n}\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(source), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	got, err := MarshalWithYAMLComments(ProcessingStep{}, dir)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), "# From the folder.") || strings.Contains(string(got), "From a test") {
		t.Errorf("got:\n%s", got)
	}
}

// -s -check reports a stale file and leaves it alone.
func TestCheckGeneratedWritesNothing(t *testing.T) {
	old := checkGeneratedOnly
	t.Cleanup(func() { checkGeneratedOnly = old })
	checkGeneratedOnly = true
	dir := t.TempDir()
	stale, missing := filepath.Join(dir, "stale"), filepath.Join(dir, "missing")
	if err := os.WriteFile(stale, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !writeGenerated(stale, []byte("new")) || !writeGenerated(missing, []byte("new")) {
		t.Error("a stale file was not reported")
	}
	if writeGenerated(stale, []byte("old")) {
		t.Error("a current file was reported")
	}
	if readFile(t, stale) != "old" {
		t.Error("the file was written")
	}
	if _, err := os.Stat(missing); !os.IsNotExist(err) {
		t.Errorf("the missing file was made: %v", err)
	}
}
