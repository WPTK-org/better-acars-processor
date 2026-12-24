package test_test

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

// dockerStages returns the instructions of each stage of the Dockerfile, with
// continued lines joined and comments left out.
func dockerStages(t *testing.T) (stages [][]string) {
	t.Helper()
	b, err := os.ReadFile(testutil.Repo("Dockerfile"))
	if err != nil {
		t.Fatal(err)
	}
	line := ""
	for _, l := range strings.Split(string(b), "\n") {
		l = strings.TrimSpace(l)
		if strings.HasPrefix(l, "#") {
			continue
		}
		if part, more := strings.CutSuffix(l, "\\"); more {
			line += part
			continue
		}
		line += l
		if strings.HasPrefix(line, "FROM ") {
			stages = append(stages, nil)
		}
		if line != "" && len(stages) > 0 {
			stages[len(stages)-1] = append(stages[len(stages)-1], line)
		}
		line = ""
	}
	if len(stages) < 2 {
		t.Fatalf("expected a build stage and a final stage, got %d", len(stages))
	}
	return stages
}

func TestDockerfileBasesArePinned(t *testing.T) {
	pinned := regexp.MustCompile(`:[0-9]+\.[0-9]+[^@ ]*@sha256:[0-9a-f]{64}( |$)`)
	for _, stage := range dockerStages(t) {
		if !pinned.MatchString(stage[0]) {
			t.Errorf("not pinned by tag and digest: %s", stage[0])
		}
	}
}

func TestDockerfileFinalStage(t *testing.T) {
	stages := dockerStages(t)
	final := stages[len(stages)-1]
	has := func(want string) {
		t.Helper()
		for _, line := range final {
			if line == want {
				return
			}
		}
		t.Errorf("the final stage lacks %q", want)
	}
	has("USER 10001:10001")
	has("WORKDIR /data")
	has("VOLUME /data")
	has("ENV ACARS_PROCESSOR_LISTEN=:15580")
	has("EXPOSE 15580")
	has(`HEALTHCHECK --interval=1m --timeout=10s --start-period=10m CMD ["/better-acars-processor", "-healthcheck"]`)
	for _, line := range final {
		// A RUN there would need the target's processor, or emulation of it.
		if strings.HasPrefix(line, "RUN ") {
			t.Errorf("the final stage runs a command: %s", line)
		}
	}
}

// Other platforms are cross-compiled on the machine that builds, so no step
// needs emulation.
func TestDockerfileCrossCompiles(t *testing.T) {
	build := dockerStages(t)[0]
	if !strings.HasPrefix(build[0], "FROM --platform=$BUILDPLATFORM ") {
		t.Errorf("the build stage does not run on the building machine: %s", build[0])
	}
	all := strings.Join(build, "\n")
	for _, want := range []string{"ARG TARGETOS", "ARG TARGETARCH", "ARG TARGETVARIANT", "GOOS=", "GOARCH=", "GOARM="} {
		if !strings.Contains(all, want) {
			t.Errorf("the build stage lacks %q", want)
		}
	}
}

// Editing a source file must not download the modules again, and nothing
// private or bulky in a checkout goes to the builder.
func TestDockerfileBuildContext(t *testing.T) {
	all := strings.Join(dockerStages(t)[0], "\n")
	download := strings.Index(all, "go mod download")
	sources := strings.Index(all, "COPY . ")
	if download < 0 || sources < download {
		t.Error("the modules are not downloaded before the sources are copied")
	}
	ignored, err := os.ReadFile(testutil.Repo(".dockerignore"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Fields(string(ignored))
	for _, want := range []string{
		".git", ".env", "**/*.db*", "dist", "examples", "**/better-acars-processor.log*", "messages.jsonl",
		"**/config.yaml", "**/*.draft.yaml", "**/*.previous.yaml", "**/.*.tmp",
		"**/" + config.AuthFileName, "**/" + config.SetupCodeFileName, "**/" + config.RecordingFolder,
	} {
		if !slices.Contains(lines, want) {
			t.Errorf(".dockerignore lacks %q", want)
		}
	}
}
