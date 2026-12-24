package core

import (
	"net"
	"sort"
	"time"
)

type ACARSProcessorSettings struct {
	// Whether to colour the log. Unset colours it only when it goes to a terminal.
	ColorOutput *bool `json:",omitempty" default:"false"`
	// Database configuration
	Database ACARSProcessorDatabaseConfig `json:",omitempty"`
	// Time zone for ReceivedAtISO8601 and the formatTime template function, such as America/New_York. Unset means UTC.
	Timezone string `json:",omitempty" jsonschema:"example=America/New_York" default:"America/New_York"`
	// Set logging verbosity.
	LogLevel string `json:",omitempty" jsonschema:"default=info,enum=trace,enum=debug,enum=info,enum=warn,enum=warning,enum=error,enum=fatal,enum=panic" default:"info"`
	// Deprecated: start the program with -profile-port or ACARS_PROCESSOR_PROFILE_PORT instead, which cannot be changed from the web interface. A port to serve the Go profiler on, to this machine only (example: http://127.0.0.1:6060/debug/pprof/heap). 0 is off. It works until 4.0, with a warning.
	ProfilingPort int `json:",omitempty" jsonschema:"default=0,minimum=0,maximum=65535" default:"0"`
	// How many messages to queue. Unset means 1000, and if your steps take a long time, use no less. A waiting message takes about 10 KB of memory, and the longest that is read (64 KiB) about 200 KB.
	MessageQueueSize int `json:",omitempty" jsonschema:"default=1000,minimum=0,maximum=1000000" default:"1000"`
	// A kill switch for public posts: while a file exists at this path, nothing is sent to any receiver marked Public. Create it to stop posting and delete it to go on. Messages skipped meanwhile are not sent later. A relative path starts at the config file's folder.
	PublicKillSwitchFile string `json:",omitempty" jsonschema:"example=./stop-public-posts" default:"./stop-public-posts" path:"true"`
	// Hide the names of aircraft owners and operators from receivers marked Public. Off by default, so the names are shown. When on, a name that a lookup returns is replaced with [redacted], in its own field and wherever else the message spells it that way; other spellings are not found. Private receivers still get the names, and a Forward receiver passes on the decoder's own line unchanged.
	HideOwnerNamesFromPublic bool `json:",omitempty" jsonschema:"default=false" default:"false"`
	// Ask planespotters.net for a photo of the aircraft when a message is sent to a receiver, for ACARSProcessor.ThumbnailLink, ImageLink and ImageCredit. It gets the aircraft's ICAO address, and its tail code if the message has no address, or there is no photo for that address. On unless this is false; then nothing is asked and those fields stay empty.
	PhotoLookup *bool `json:",omitempty" jsonschema:"default=true" default:"true"`
	// The folder where reference data that is downloaded is kept, such as the aircraft database. A relative path starts at the config file's folder, so in the container it is on the data volume. Unset means reference-data.
	ReferenceDataDirectory string `json:",omitempty" jsonschema:"default=reference-data" default:"reference-data" path:"true"`
	// How log lines are written: text, or json with one object per line and never any colour.
	LogFormat string `json:",omitempty" jsonschema:"default=text,enum=text,enum=json" default:"text"`
	// Whether to refrain from printing timestamps in logs.
	LogHideTimestamps bool `json:",omitempty" jsonschema:"default=false" default:"false"`
	// Daily limits of the LLM filter and annotator.
	LLM LLMSettings `json:",omitempty"`
	// Health check, metrics and recent messages over HTTP.
	HTTPServer HTTPServerConfig `json:",omitempty"`
	// Keep the raw lines the program receives, for replay.
	Recording RecordingSettings `json:",omitempty"`
	// Refuse HTTP calls to private, loopback and link-local addresses, except those in AllowedPrivateAddresses. Off by default, so webhooks and tar1090 on your own network work.
	BlockPrivateAddresses bool `json:",omitempty" jsonschema:"default=false" default:"false"`
	// Host names, IP addresses or ranges (192.168.1.0/24) that may be called when BlockPrivateAddresses is on.
	AllowedPrivateAddresses []string `json:",omitempty"`
	// ACARSHub connection settings.
	ACARSHub ACARSHubConfig
}

type ACARSProcessorDatabaseConfig struct {
	// Whether or not to use a database to save messages.
	Enabled bool `json:",omitempty" jsonschema:"default=false" default:"false"`
	// Type of database to use
	Type string `json:"" jsonschema:"default=sqlite,enum=sqlite,enum=mariadb,enum=mysql" default:"sqlite"`
	// Connection string (if using an external database). Make the database with CREATE DATABASE ... CHARACTER SET utf8mb4: in one with latin1, a message with another character is not saved.
	ConnectionString string `json:",omitempty" jsonschema:"example=user:pass@tcp(127.0.0.1:3306)/dbname?charset=utf8mb4&parseTime=True&loc=Local" default:"user:pass@tcp(127.0.0.1:3306)/dbname?charset=utf8mb4&parseTime=True&loc=Local" secret:"true"`
	// How many days processed messages are kept. Unset or 0 keeps a database on disk for ever and one in memory for 1 day. Unprocessed messages, and the newest ones PreviousMessageSimilarity looks back at, are never deleted by age. With the database off, only those newest ones are kept.
	RetentionDays int `json:",omitempty" jsonschema:"default=0,minimum=0,maximum=2147483647" default:"0"`
	// Path to the database file (if using SQLITE). Unset or "" means ./messages.db; ":memory:" keeps the database in memory, up to 128 MB (16 MB in a 32-bit program): before that is full, the oldest messages and positions are deleted.
	SQLiteDatabasePath string `json:",omitempty" jsonschema:"default=./messages.db" default:"./messages.db" path:"true" writes:"true"`
}

type ACARSHubConfig struct {
	// ACARS-specific settings when connecting to ACARSHub.
	ACARS ACARSConnectionConfig
	// VDLM2-specific settings when connecting to ACARSHub.
	VDLM2 VDLM2ConnectionConfig
	// More connections carrying ACARS-format JSON, such as Inmarsat L-band (IMSL) and Iridium (IRDM) from acars_router. Their messages are handled as ACARS ones, with ACARS.SelectedFields.
	Additional []AdditionalConnectionConfig `json:",omitempty"`
	// Maximum number of requests from ACARSHub to process at once. Unset means 1.
	MaxConcurrentRequests int `jsonschema:"default=1,minimum=0,maximum=1000" default:"1"`
	// Which messages are kept when they are received.
	Intake IntakeConfig
}

type ACARSJSONConnection struct {
	// With Transport tcp, the IP or DNS name serving JSON on Port, such as acars_router: unset means this source is off. With a listen transport, the local address to listen on, where unset means every address.
	Host string `json:",omitempty" jsonschema:"example=acars_router" default:"acars_router"` // the default tag feeds only the example YAML: ApplyDefaults never sets Host
	// How messages arrive. tcp connects to Host and Port. tcp-listen and udp-listen wait on Port for a decoder or router to send to this program; anyone who can reach the port can send messages.
	Transport string `json:",omitempty" jsonschema:"default=tcp,enum=tcp,enum=tcp-listen,enum=udp-listen" default:"tcp"`
}

// AdditionalConnectionConfig is one more source of ACARS-format JSON.
type AdditionalConnectionConfig struct {
	// Put in ACARSProcessor.SourceTag on every message from this connection, to tell the sources apart.
	Tag string `jsonschema:"required,example=IMSL,example=IRDM" default:"IMSL"`
	ACARSJSONConnection
	// JSON port, as for ACARS. acars_router serves IMSL on 15557 and IRDM on 15558.
	Port int `jsonschema:"required,minimum=1,maximum=65535" default:"15557"`
}

type ACARSConnectionConfig struct {
	ACARSJSONConnection
	// ACARS JSON port. With tcp, acars_router serves ACARS on 15550 (and Inmarsat L-band on 15557, Iridium on 15558). With a listen transport, the port to send to, such as 5550. Unset means 15550 when Host is set. A listen transport with no Port is off. ACARS Hub v4 serves no JSON port: use acars_router.
	Port int `jsonschema:"example=15550,minimum=0,maximum=65535" default:"15550"`
	// Only provide these fields to configured steps.
	SelectedFields []string
}

type VDLM2ConnectionConfig struct {
	ACARSJSONConnection
	// VDLM2 JSON port. With tcp, acars_router serves VDLM2 on 15555. With a listen transport, the port to send to, such as 5555. Unset means 15555 when Host is set. A listen transport with no Port is off. ACARS Hub v4 serves no JSON port: use acars_router.
	Port int `jsonschema:"example=15555,minimum=0,maximum=65535" default:"15555"`
	// Only provide these fields to configured steps.
	SelectedFields []string
}

func (ac ACARSConnectionConfig) GetDefaultFields() (s []string) {
	a := ACARSMessage{}.GetDefaultFields()
	for f := range a {
		s = append(s, f)
	}
	sort.Strings(s)
	return s
}

func (vc VDLM2ConnectionConfig) GetDefaultFields() (s []string) {
	v := VDLM2Message{}.GetDefaultFields()
	for f := range v {
		s = append(s, f)
	}
	sort.Strings(s)
	return s
}

var Dialer = net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}

// RecordingSettings is the recording of raw lines.
type RecordingSettings struct {
	// How many megabytes of raw lines to keep in the recording folder, beside the config file, for replay. The oldest are deleted above this. 0 is off, and nothing is recorded. Lines are real radio traffic, readable by the account that runs the program only. Recording pauses while the disk has less than 1 GiB free.
	KeepMegabytes int `json:",omitempty" jsonschema:"default=0,minimum=0,maximum=2000" default:"0"`
}

// HTTPServerConfig is the server for health, metrics and recent messages.
type HTTPServerConfig struct {
	// Deprecated: start the program with -listen or ACARS_PROCESSOR_LISTEN instead; this is used only when neither is given, and it warns. It works until 4.0. Unset means 127.0.0.1:15580.
	Address string `json:",omitempty" jsonschema:"example=127.0.0.1:8080"`
	// Keep every position a message or an ADS-B annotator gives, in the database, and serve them: /api/tracks lists the aircraft, and /api/tracks/{tail or ICAO} gives one as GeoJSON. None are kept while any step redacts. Positions are deleted with messages (Database.RetentionDays; without a database, after a day, when memory for them is short, and at a stop).
	Tracks bool `json:",omitempty" default:"false"`
}
