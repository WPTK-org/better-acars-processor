package config_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/receivers"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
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
	old := core.HTTPClient.Transport
	core.HTTPClient.Transport = r
	t.Cleanup(func() { core.HTTPClient.Transport = old })
	return r
}

func TestEmptyRegistrationMakesNoRequest(t *testing.T) {
	network := blockNetwork(t)
	receivers.AddPhotoLinks(core.NewStore(), core.APMessage{core.ACARSProcessorPrefix + "TailCode": ""})
	if len(network.urls) != 0 {
		t.Errorf("requested %v for an empty registration", network.urls)
	}
}

func TestGenerateDocsWritesBothFilesInOneRun(t *testing.T) {
	t.Chdir(testutil.Repo("."))
	network := blockNetwork(t)
	testutil.RestoreLogLevel(t)
	oldExample, oldFields, oldDoc := config.ExampleConfigPath, config.FieldsDocPath, config.FieldsDoc
	t.Cleanup(func() {
		config.ExampleConfigPath, config.FieldsDocPath, config.FieldsDoc = oldExample, oldFields, oldDoc
	})
	dir := t.TempDir()
	config.ExampleConfigPath = filepath.Join(dir, "config_all_options.yaml")
	config.FieldsDocPath = filepath.Join(dir, "default_fields.md")

	// Neither file exists, so the example config counts as changed. That must
	// not stop the fields document from being written.
	config.GenerateDocs()

	for _, path := range []string{config.ExampleConfigPath, config.FieldsDocPath} {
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
	testutil.RestoreLogLevel(t)
	// GenerateSchema reads Go comments from "./" and writes to a relative path.
	t.Chdir(testutil.Repo("."))
	dir, err := os.MkdirTemp(".", "test-schema-")
	if err != nil {
		t.Fatal(err)
	}
	old := config.SchemaFilePath
	t.Cleanup(func() {
		config.SchemaFilePath = old
		if err := os.RemoveAll(dir); err != nil {
			t.Error(err)
		}
	})
	config.SchemaFilePath = filepath.Join(dir, "schema.json")

	config.GenerateSchema()

	got, err := os.ReadFile(config.SchemaFilePath)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"\n  \"$id\": \"" + config.SchemaID + "\"", "\n  \"$defs\": {"} {
		if !strings.Contains(string(got), want) {
			t.Errorf("schema lacks %q", want)
		}
	}
}

// The example shows each pointer's own example value, not true for all.
func TestExampleConfigPointerValues(t *testing.T) {
	t.Chdir(testutil.Repo("."))
	testutil.RestoreLogLevel(t)
	oldExample, oldFields, oldDoc := config.ExampleConfigPath, config.FieldsDocPath, config.FieldsDoc
	t.Cleanup(func() {
		config.ExampleConfigPath, config.FieldsDocPath, config.FieldsDoc = oldExample, oldFields, oldDoc
	})
	dir := t.TempDir()
	config.ExampleConfigPath = filepath.Join(dir, "config_all_options.yaml")
	config.FieldsDocPath = filepath.Join(dir, "default_fields.md")
	config.GenerateDocs()
	got := testutil.ReadFile(t, config.ExampleConfigPath)
	for _, want := range []string{"HasText: false\n", "FreetextTermPresent: false\n", "FromGroundStation: true\n"} {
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
	if err := json.Unmarshal([]byte(testutil.ReadFile(t, testutil.Repo("schema.json"))), &schema); err != nil {
		t.Fatal(err)
	}
	if got := schema.Defs["ProcessingStep"].MinProperties; got != 1 {
		t.Errorf("minProperties = %d, want 1", got)
	}
}

// Generating does not change the log level, and each SelectedFields gets
// examples.
func TestGeneratorLeavesLogLevelAlone(t *testing.T) {
	t.Chdir(testutil.Repo("."))
	testutil.RestoreLogLevel(t)
	old := config.SchemaFilePath
	t.Cleanup(func() { config.SchemaFilePath = old })
	config.SchemaFilePath = filepath.Join(t.TempDir(), "schema.json")
	log.SetLevel(log.WarnLevel)
	config.GenerateSchema()
	if got := log.GetLevel(); got != log.WarnLevel {
		t.Errorf("level = %v", got)
	}
	got := testutil.ReadFile(t, config.SchemaFilePath)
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
	got, err := config.MarshalWithYAMLComments(config.ProcessingStep{}, dir)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), "# From the folder.") || strings.Contains(string(got), "From a test") {
		t.Errorf("got:\n%s", got)
	}
}

// -s -check reports a stale file and leaves it alone.
func TestCheckGeneratedWritesNothing(t *testing.T) {
	old := config.CheckGeneratedOnly
	t.Cleanup(func() { config.CheckGeneratedOnly = old })
	config.CheckGeneratedOnly = true
	dir := t.TempDir()
	stale, missing := filepath.Join(dir, "stale"), filepath.Join(dir, "missing")
	if err := os.WriteFile(stale, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !config.WriteGenerated(stale, []byte("new")) || !config.WriteGenerated(missing, []byte("new")) {
		t.Error("a stale file was not reported")
	}
	if config.WriteGenerated(stale, []byte("old")) {
		t.Error("a current file was reported")
	}
	if testutil.ReadFile(t, stale) != "old" {
		t.Error("the file was written")
	}
	if _, err := os.Stat(missing); !os.IsNotExist(err) {
		t.Errorf("the missing file was made: %v", err)
	}
}
